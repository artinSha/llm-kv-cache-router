package api

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/admission"
	"github.com/artinSha/llm-kv-cache-router/internal/metrics"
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
	Metrics      *metrics.Metrics // served at /metrics (default: a fresh set)

	// Optional protections; a nil field switches that one off.
	Tenants *admission.Tenants     // API keys; nil accepts every request
	Limiter *admission.RateLimiter // per-tenant request rate limit
	Queue   *admission.Queue       // limit on requests at the backends at once
	Health  Health                 // which backends are usable; nil means all

	// MaxAttempts is how many backends to try when one can't be reached
	// (default 1: no retry). Only requests the backend never answered are
	// retried, so the client never sees two replies.
	MaxAttempts int
}

// Health tells the gateway which backends are usable and hears how each
// request went. *health.Tracker implements it.
type Health interface {
	Available() []*router.Backend
	// Report records a request's outcome; failed means the backend's fault.
	Report(id string, failed bool)
}

// Gateway receives client requests and forwards each to a backend.
type Gateway struct {
	cfg    Config
	client *http.Client
	log    *slog.Logger
	met    *metrics.Metrics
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
	if cfg.Tenants == nil {
		cfg.Tenants, _ = admission.ParseTenants("")
	}
	cfg.MaxAttempts = max(cfg.MaxAttempts, 1)
	if cfg.Metrics == nil {
		cfg.Metrics = metrics.New()
	}
	if q := cfg.Queue; q != nil {
		cfg.Metrics.GaugeFunc("gateway_queue_waiting", "Requests waiting for a slot.", func() float64 { return float64(q.Waiting()) })
		cfg.Metrics.GaugeFunc("gateway_queue_running", "Requests holding a slot.", func() float64 { return float64(q.Running()) })
	}
	return &Gateway{
		cfg: cfg,
		// No overall timeout: a streamed reply can take minutes. A request
		// ends when its client disconnects.
		client: &http.Client{Transport: cfg.Transport},
		log:    cfg.Logger,
		met:    cfg.Metrics,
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

// Metrics returns the gateway's metrics, so callers can add their own.
func (g *Gateway) Metrics() *metrics.Metrics { return g.met }

// Handler returns the gateway's HTTP routes.
func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", g.proxy(routingInfoChat))
	mux.HandleFunc("POST /v1/completions", g.proxy(routingInfoCompletion))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.Handle("GET /metrics", g.met.Handler())
	return mux
}

// parseFunc reads what the router needs from a request body.
type parseFunc func(body []byte, blockSize int) (*router.Request, error)

// proxy returns a handler that checks, routes and forwards requests.
//
// Checks run cheapest first: API key (401), tenant rate limit (429), the
// body (400), then a place in the queue (429 if the line is full).
func (g *Gateway) proxy(parse parseFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		start := time.Now()
		w := &statusWriter{ResponseWriter: rw}
		// Deferred so it's recorded even when the handler aborts.
		defer func() {
			g.met.Requests.WithLabelValues(r.URL.Path, w.code()).Inc()
			g.met.Duration.WithLabelValues(r.URL.Path).Observe(time.Since(start).Seconds())
		}()

		tenant, ok := g.cfg.Tenants.Identify(r)
		if !ok {
			g.met.Rejected.WithLabelValues("unauthorized").Inc()
			openai.WriteError(w, http.StatusUnauthorized, "invalid_request_error", "missing or unknown API key")
			return
		}
		if g.cfg.Limiter != nil {
			if ok, wait := g.cfg.Limiter.Allow(tenant); !ok {
				g.met.Rejected.WithLabelValues("rate_limited").Inc()
				tooManyRequests(w, wait, "rate limit exceeded")
				return
			}
		}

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

		g.met.Active.Inc()
		defer g.met.Active.Dec()
		if g.cfg.Queue != nil {
			if err := g.cfg.Queue.Acquire(r.Context()); err != nil {
				if errors.Is(err, admission.ErrQueueFull) {
					g.met.Rejected.WithLabelValues("queue_full").Inc()
					tooManyRequests(w, time.Second, "gateway busy, try again later")
				}
				return // otherwise the client left while waiting
			}
			defer g.cfg.Queue.Release()
		}

		g.serve(w, r, body, info, start)
	}
}

// tooManyRequests answers 429 with a Retry-After header (whole seconds,
// at least 1) telling the client when to try again.
func tooManyRequests(w http.ResponseWriter, wait time.Duration, msg string) {
	secs := max(1, int(math.Ceil(wait.Seconds())))
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	openai.WriteError(w, http.StatusTooManyRequests, "rate_limit_error", msg)
}

// serve picks a backend and forwards the request, trying another backend
// (up to MaxAttempts in all) if the chosen one can't be reached.
func (g *Gateway) serve(w http.ResponseWriter, r *http.Request, body []byte, info *router.Request, start time.Time) {
	var tried []string // backends that couldn't be reached
	for {
		candidates := g.candidates(tried)
		if len(candidates) == 0 {
			if len(tried) == 0 {
				g.met.Rejected.WithLabelValues("no_backends").Inc()
				w.Header().Set("Retry-After", "1")
				openai.WriteError(w, http.StatusServiceUnavailable, "server_error", "no backends available")
			} else {
				openai.WriteError(w, http.StatusBadGateway, "server_error", "backend unreachable")
			}
			return
		}
		backend, err := g.cfg.Router.Pick(info, candidates)
		if err != nil {
			openai.WriteError(w, http.StatusServiceUnavailable, "server_error", err.Error())
			return
		}

		err = g.attempt(w, r, body, info, backend, start)
		clientGone := r.Context().Err() != nil
		if errors.Is(err, errNoReply) && !clientGone {
			tried = append(tried, backend.ID)
			if len(tried) < g.cfg.MaxAttempts {
				g.log.Warn("backend unreachable, trying another", "backend", backend.ID, "err", err)
				continue
			}
			g.log.Warn("backend unreachable", "backend", backend.ID, "err", err)
			openai.WriteError(w, http.StatusBadGateway, "server_error", "backend "+backend.ID+" unreachable")
			return
		}
		if err != nil && !clientGone {
			g.log.Warn("proxy request failed", "backend", backend.ID, "path", r.URL.Path, "err", err)
		}
		// If a non-streamed reply was cut off, drop the connection so the
		// client sees an error rather than a short reply that looks
		// complete. (A cut-off stream already ended with an error event.)
		if errors.Is(err, errTruncated) && !isEventStream(w.Header()) {
			panic(http.ErrAbortHandler)
		}
		return
	}
}

// attempt forwards the request to backend and records how it went: the
// per-backend metrics, the policy's own bookkeeping (Observer), and, if
// the client is still there, whether the backend failed (5xx, no reply or
// a cut-off reply) for the health tracker.
func (g *Gateway) attempt(w http.ResponseWriter, r *http.Request, body []byte, info *router.Request, backend *router.Backend, start time.Time) error {
	g.met.BackendRequests.WithLabelValues(backend.ID).Inc()
	inFlight := g.met.BackendInFlight.WithLabelValues(backend.ID)
	inFlight.Inc()
	obs, _ := g.cfg.Router.(router.Observer)
	if obs != nil {
		obs.Started(backend, info)
	}
	status, err := g.forward(w, r, body, backend, start)
	if obs != nil {
		obs.Finished(backend, info, err)
	}
	inFlight.Dec()

	// A client that left isn't the backend's fault.
	if r.Context().Err() == nil {
		failed := err != nil || status >= 500
		if failed {
			g.met.BackendFailures.WithLabelValues(backend.ID).Inc()
		}
		if g.cfg.Health != nil {
			g.cfg.Health.Report(backend.ID, failed)
		}
	}
	return err
}

// candidates returns the usable backends, leaving out those already tried.
func (g *Gateway) candidates(tried []string) []*router.Backend {
	all := g.cfg.Backends
	if g.cfg.Health != nil {
		all = g.cfg.Health.Available()
	}
	if len(tried) == 0 {
		return all
	}
	out := make([]*router.Backend, 0, len(all))
	for _, b := range all {
		if !slices.Contains(tried, b.ID) {
			out = append(out, b)
		}
	}
	return out
}

// errNoReply means the backend gave no reply (it couldn't be reached, or
// the connection broke before a response arrived). Nothing has been
// written to the client, so the request can be sent elsewhere. Resending
// is harmless: generating text changes nothing on the backend.
var errNoReply = errors.New("no reply from backend")

// forward sends body to backend and passes the reply back to w. It returns
// the backend's status code, and an error if the request didn't complete,
// including when the client disconnected (context.Canceled). On errNoReply
// nothing has been written to w.
func (g *Gateway) forward(w http.ResponseWriter, r *http.Request, body []byte, backend *router.Backend, start time.Time) (int, error) {
	// Tie the backend request to the client's: if the client disconnects,
	// the backend stops working on it too.
	up, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		backend.URL+r.URL.Path, bytes.NewReader(body))
	if err != nil {
		openai.WriteError(w, http.StatusInternalServerError, "server_error", err.Error())
		return 0, err
	}
	copyHeaders(up.Header, r.Header)
	if g.cfg.Tenants.Enabled() {
		up.Header.Del("Authorization") // gateway keys aren't for backends
	}

	resp, err := g.client.Do(up)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", errNoReply, err)
	}
	defer resp.Body.Close()

	copyHeaders(w.Header(), resp.Header)
	w.Header().Set(BackendHeader, backend.ID)
	w.WriteHeader(resp.StatusCode)
	if isEventStream(resp.Header) {
		timer := &streamTimer{m: g.met, start: start}
		return resp.StatusCode, relaySSE(w, resp.Body, timer.event)
	}
	return resp.StatusCode, relayBody(w, resp.Body)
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
