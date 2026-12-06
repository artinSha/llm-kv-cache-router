package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
	"github.com/artinSha/llm-kv-cache-router/internal/prefix"
	"github.com/artinSha/llm-kv-cache-router/internal/router"
)

// BackendHeader is added to every reply and names the backend that served
// it, so benchmarks can record where each request went.
const BackendHeader = "X-Routed-To"

// Config configures a Gateway.
type Config struct {
	Router       router.Router
	Backends     []*router.Backend // always in the same order
	BlockSize    int               // tokens per block; should match the backends (default 16)
	MaxBodyBytes int64             // largest request accepted (default 16 MiB)
	Transport    http.RoundTripper // how requests reach backends (default NewTransport())
	Logger       *slog.Logger
}

// Gateway receives client requests and forwards each to a backend.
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
		// No overall timeout: a streamed reply can take minutes. A request
		// ends when its client disconnects.
		client: &http.Client{Transport: cfg.Transport},
		log:    cfg.Logger,
	}
}

// NewTransport returns the connection pool used to reach backends. Go's
// default keeps only 2 open connections per backend for reuse; under load
// the gateway would keep reconnecting, adding delay unrelated to routing.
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

// parseFunc reads what the router needs from a request body.
type parseFunc func(body []byte, blockSize int) (*router.Request, error)

// proxy returns a handler that routes and forwards requests.
func (g *Gateway) proxy(parse parseFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Read the whole body: it's needed for routing and is then sent on
		// byte for byte.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, g.cfg.MaxBodyBytes))
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				openai.WriteError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request body too large")
				return
			}
			openai.WriteError(w, http.StatusBadRequest, "invalid_request_error", "reading body: "+err.Error())
			return
		}
		info, err := parse(body, g.cfg.BlockSize)
		if err != nil {
			openai.WriteError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}

		backend, err := g.cfg.Router.Pick(info, g.cfg.Backends)
		if err != nil {
			openai.WriteError(w, http.StatusServiceUnavailable, "server_error", err.Error())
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
		// If a non-streamed reply was cut off, drop the connection so the
		// client sees an error rather than a short reply that looks
		// complete. (A cut-off stream already ended with an error event.)
		if errors.Is(err, errTruncated) && !isEventStream(w.Header()) {
			panic(http.ErrAbortHandler)
		}
	}
}

// forward sends body to backend and passes the reply back to w. It
// returns an error if the request didn't complete, including when the
// client disconnected (context.Canceled).
func (g *Gateway) forward(w http.ResponseWriter, r *http.Request, body []byte, backend *router.Backend) error {
	// Tie the backend request to the client's: if the client disconnects,
	// the backend stops working on it too.
	up, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		backend.URL+r.URL.Path, bytes.NewReader(body))
	if err != nil {
		openai.WriteError(w, http.StatusInternalServerError, "server_error", err.Error())
		return err
	}
	copyHeaders(up.Header, r.Header)

	resp, err := g.client.Do(up)
	if err != nil {
		if r.Context().Err() == nil {
			openai.WriteError(w, http.StatusBadGateway, "server_error", "backend "+backend.ID+" unreachable")
		}
		return err
	}
	defer resp.Body.Close()

	copyHeaders(w.Header(), resp.Header)
	w.Header().Set(BackendHeader, backend.ID)
	w.WriteHeader(resp.StatusCode)
	if isEventStream(resp.Header) {
		return relaySSE(w, resp.Body)
	}
	return relayBody(w, resp.Body)
}

// hopByHop headers describe one network connection, not the request, so
// they aren't passed on (RFC 9110 §7.6.1). Content-Length is also dropped;
// Go sets it from what is actually written.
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
