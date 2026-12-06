package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
	"github.com/artinSha/llm-kv-cache-router/internal/prefix"
	"github.com/artinSha/llm-kv-cache-router/internal/router"
)

// BackendHeader is set on every proxied response to the ID of the backend
// that served it. The load generator records it so benchmarks can show
// where each request went.
const BackendHeader = "X-Routed-To"

// Config configures a Gateway.
type Config struct {
	Router router.Router
	// Backends is the pool, in a stable order (policies like round-robin
	// depend on it).
	Backends []*router.Backend
	// BlockSize is the tokens per prefix block. Defaults to
	// prefix.DefaultBlockSize. Should match the backends' cache block size.
	BlockSize int
	// MaxBodyBytes caps the request body size. Defaults to 16 MiB, enough
	// for very long agent contexts.
	MaxBodyBytes int64
	// Transport sends upstream requests. Defaults to NewTransport().
	Transport http.RoundTripper
	Logger    *slog.Logger
}

// Gateway is the HTTP front end: it routes each request to a backend and
// relays the response.
type Gateway struct {
	cfg    Config
	client *http.Client
	log    *slog.Logger
}

// New returns a Gateway, filling in defaults for unset Config fields.
func New(cfg Config) *Gateway {
	if cfg.BlockSize < 1 {
		cfg.BlockSize = prefix.DefaultBlockSize
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 16 << 20
	}
	if cfg.Transport == nil {
		cfg.Transport = NewTransport()
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Gateway{
		cfg: cfg,
		// No client-wide Timeout: a streamed response can legitimately
		// last minutes. Requests end when the client's context ends.
		client: &http.Client{Transport: cfg.Transport},
		log:    cfg.Logger,
	}
}

// NewTransport returns the upstream transport. The main change from
// http.DefaultTransport is a much larger idle-connection pool per backend.
// The default keeps only 2 idle connections per host, so under load the
// gateway would keep opening and closing TCP connections to the same few
// backends, adding latency that has nothing to do with routing.
func NewTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConns = 1024
	t.MaxIdleConnsPerHost = 256
	t.IdleConnTimeout = 90 * time.Second
	return t
}

// Handler returns the gateway's HTTP routes.
func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", g.proxy(routingInfoChat))
	mux.HandleFunc("POST /v1/completions", g.proxy(routingInfoCompletion))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("ok\n"))
	})
	return mux
}

// parseFunc turns a request body into routing info.
type parseFunc func(body []byte, blockSize int) (*router.Request, error)

// proxy returns a handler that routes and forwards one kind of request.
func (g *Gateway) proxy(parse parseFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Read the whole body: we need it to route, and we must forward
		// the exact same bytes afterwards.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, g.cfg.MaxBodyBytes))
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				writeError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request body too large")
				return
			}
			writeError(w, http.StatusBadRequest, "invalid_request_error", "reading body: "+err.Error())
			return
		}
		info, err := parse(body, g.cfg.BlockSize)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}

		backend, err := g.cfg.Router.Pick(info, g.cfg.Backends)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "server_error", err.Error())
			return
		}

		obs, _ := g.cfg.Router.(router.Observer)
		if obs != nil {
			obs.Started(backend, info)
		}
		err = g.forward(w, r, body, backend)
		if obs != nil {
			obs.Finished(backend, info, err)
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			g.log.Warn("proxy request failed", "backend", backend.ID, "path", r.URL.Path, "err", err)
		}
	}
}

// forward sends body to backend and relays the response to w. It returns
// a non-nil error if the request did not complete normally, including
// when the client disconnected (context.Canceled).
func (g *Gateway) forward(w http.ResponseWriter, r *http.Request, body []byte, backend *router.Backend) error {
	// The upstream request uses the client's context, so a client that
	// disconnects cancels the backend request too and frees its capacity.
	up, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		backend.URL+r.URL.Path, bytes.NewReader(body))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "server_error", err.Error())
		return err
	}
	copyHeaders(up.Header, r.Header)

	resp, err := g.client.Do(up)
	if err != nil {
		if r.Context().Err() == nil {
			writeError(w, http.StatusBadGateway, "server_error", "backend "+backend.ID+" unreachable")
		}
		return err
	}
	defer resp.Body.Close()

	copyHeaders(w.Header(), resp.Header)
	w.Header().Set(BackendHeader, backend.ID)
	w.WriteHeader(resp.StatusCode)
	return relay(w, resp.Body)
}

// relay copies the response body to the client, flushing after every
// read so streamed tokens reach the client as soon as they arrive.
func relay(w http.ResponseWriter, body io.Reader) error {
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// hopByHop headers describe a single connection and must not be forwarded
// by a proxy (RFC 9110 section 7.6.1). Content-Length is dropped too: Go
// sets it, or uses chunked encoding, from what is actually written.
var hopByHop = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Connection":    true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
	"Content-Length":      true,
}

func copyHeaders(dst, src http.Header) {
	for k, vs := range src {
		if hopByHop[k] {
			continue
		}
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}

func writeError(w http.ResponseWriter, status int, typ, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(openai.ErrorResponse{Error: openai.ErrorDetail{Message: msg, Type: typ}})
}
