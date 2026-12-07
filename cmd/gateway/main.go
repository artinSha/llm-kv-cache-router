// Command gateway runs the routing gateway in front of a pool of
// OpenAI-compatible backends.
//
// Example, with two fake backends:
//
//	go run ./cmd/fakebackend -addr :8001 &
//	go run ./cmd/fakebackend -addr :8002 &
//	go run ./cmd/gateway -backends http://localhost:8001,http://localhost:8002
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/admission"
	"github.com/artinSha/llm-kv-cache-router/internal/api"
	"github.com/artinSha/llm-kv-cache-router/internal/discovery"
	"github.com/artinSha/llm-kv-cache-router/internal/health"
	"github.com/artinSha/llm-kv-cache-router/internal/metrics"
	"github.com/artinSha/llm-kv-cache-router/internal/prefix"
	"github.com/artinSha/llm-kv-cache-router/internal/router"
)

func main() {
	f := parseFlags()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := build(ctx, f, log)
	if err != nil {
		log.Error(err.Error())
		os.Exit(2)
	}
	if err := serve(ctx, f.addr, api.New(cfg).Handler()); err != nil {
		log.Error("server failed", "err", err)
		os.Exit(1)
	}

	// Record how the prefix policy made its choices, for benchmark notes.
	if p, ok := cfg.Router.(*router.PrefixAware); ok {
		d, e := p.Decisions(), p.Estimate()
		log.Info("prefix decisions", "match", d.Match, "hashed", d.Hashed,
			"no_blocks", d.NoBlocks, "overruled", d.Overruled,
			"estimated_hit_rate", fmt.Sprintf("%.4f", e.HitRate()))
	}
}

// flags are the command-line settings.
type flags struct {
	addr                 string
	backends             string // static list
	backendsDNS          string // or a DNS name to look up
	dnsInterval          time.Duration
	policy               string
	blockSize            int
	prefix               router.PrefixConfig
	apiKeys              string
	rateLimit            float64
	rateBurst            int
	maxRunning           int
	maxRunningPerBackend int
	maxQueue             int
	healthInterval       time.Duration
	retries              int
}

func parseFlags() flags {
	f := flags{prefix: router.DefaultPrefixConfig()}
	flag.StringVar(&f.addr, "addr", ":8000", "listen address")
	flag.StringVar(&f.backends, "backends", "",
		"comma-separated backends, each URL or id=URL (id defaults to host:port)")
	flag.StringVar(&f.backendsDNS, "backends-dns", "",
		"find backends by DNS instead: name:port, one backend per address (e.g. a Kubernetes headless Service)")
	flag.DurationVar(&f.dnsInterval, "dns-interval", 5*time.Second, "with -backends-dns: time between lookups")
	flag.StringVar(&f.policy, "policy", "roundrobin", "routing policy: roundrobin, leastload-requests, leastload-tokens, prefix")
	flag.IntVar(&f.blockSize, "block-size", prefix.DefaultBlockSize, "tokens per prefix block; match the backends' cache block size")
	flag.Float64Var(&f.prefix.LoadFactor, "load-factor", f.prefix.LoadFactor,
		"prefix policy: how far above average load a backend may go (>= 1); higher favours cache reuse")
	flag.IntVar(&f.prefix.MinMatchBlocks, "min-match-blocks", f.prefix.MinMatchBlocks, "prefix policy: shortest cache match to follow, in blocks")
	flag.IntVar(&f.prefix.IndexBlocks, "index-blocks", f.prefix.IndexBlocks, "prefix policy: assumed cache size per backend, in blocks")

	flag.StringVar(&f.apiKeys, "api-keys", "", "require API keys: key=tenant,key=tenant (default: accept all)")
	flag.Float64Var(&f.rateLimit, "rate-limit", 0, "requests per second allowed per tenant (0 = no limit)")
	flag.IntVar(&f.rateBurst, "rate-burst", 10, "requests a tenant may send at once before -rate-limit applies")
	flag.IntVar(&f.maxRunning, "max-running", 0, "most requests at the backends at once; more wait in line (0 = no limit)")
	flag.IntVar(&f.maxRunningPerBackend, "max-running-per-backend", 0,
		"like -max-running, but this many per backend in the pool, following it as it changes")
	flag.IntVar(&f.maxQueue, "max-queue", 256, "with -max-running: most requests waiting; beyond this, 429")
	flag.DurationVar(&f.healthInterval, "health-interval", time.Second, "time between backend health checks (0 = no health checks or circuit breaker)")
	flag.IntVar(&f.retries, "retries", 1, "other backends to try when one can't be reached")
	flag.Parse()
	return f
}

// build checks the flags and sets up the gateway's parts: the backends
// (a fixed list, or DNS lookups that keep it current), the routing
// policy, admission control, and health tracking. Background work (health
// checks, DNS lookups) runs until ctx ends.
func build(ctx context.Context, f flags, log *slog.Logger) (api.Config, error) {
	switch {
	case (f.backends == "") == (f.backendsDNS == ""):
		return api.Config{}, errors.New("give exactly one of -backends or -backends-dns")
	case f.maxRunning > 0 && f.maxRunningPerBackend > 0:
		return api.Config{}, errors.New("give at most one of -max-running and -max-running-per-backend")
	case f.backendsDNS != "" && f.healthInterval <= 0:
		return api.Config{}, errors.New("-backends-dns needs health checks (-health-interval > 0)")
	}
	var (
		backends []*router.Backend // empty with DNS until the first lookup
		lookup   discovery.LookupFunc
		err      error
	)
	if f.backendsDNS != "" {
		lookup, err = discovery.DNS(f.backendsDNS)
	} else {
		backends, err = parseBackends(f.backends)
	}
	if err != nil {
		return api.Config{}, fmt.Errorf("invalid backends: %w", err)
	}
	rt, err := newRouter(f.policy, f.prefix)
	if err != nil {
		return api.Config{}, fmt.Errorf("invalid -policy: %w", err)
	}
	tenants, err := admission.ParseTenants(f.apiKeys)
	if err != nil {
		return api.Config{}, fmt.Errorf("invalid -api-keys: %w", err)
	}

	met := metrics.New()
	addPrefixMetrics(met, rt)
	cfg := api.Config{
		Router:      rt,
		Backends:    backends,
		BlockSize:   f.blockSize,
		Logger:      log,
		Metrics:     met,
		Tenants:     tenants,
		MaxAttempts: 1 + max(f.retries, 0),
	}
	if f.rateLimit > 0 {
		cfg.Limiter = admission.NewRateLimiter(f.rateLimit, f.rateBurst)
	}
	switch {
	case f.maxRunning > 0:
		cfg.Queue = admission.NewQueue(f.maxRunning, f.maxQueue)
	case f.maxRunningPerBackend > 0:
		// With DNS there are no backends yet; the first lookup, made at
		// once, sets the real limit.
		cfg.Queue = admission.NewQueue(f.maxRunningPerBackend*len(backends), f.maxQueue)
	}

	if f.healthInterval > 0 {
		tracker := newTracker(backends, f.healthInterval, rt, met, log)
		cfg.Health = tracker
		go tracker.Run(ctx)
		if lookup != nil {
			go discovery.Watch(ctx, f.dnsInterval, lookup, func(bs []*router.Backend) {
				tracker.SetBackends(bs)
				if f.maxRunningPerBackend > 0 {
					cfg.Queue.SetMaxRunning(f.maxRunningPerBackend * len(bs))
				}
			}, log)
		}
	}

	ids := make([]string, len(backends))
	for i, b := range backends {
		ids[i] = b.ID
	}
	log.Info("gateway listening", "addr", f.addr, "policy", rt.Name(), "backends", ids, "backends_dns", f.backendsDNS,
		"api_keys", tenants.Enabled(), "rate_limit", f.rateLimit, "max_running", f.maxRunning,
		"max_running_per_backend", f.maxRunningPerBackend, "health_interval", f.healthInterval, "retries", cfg.MaxAttempts-1)
	if f.policy == "prefix" {
		log.Info("prefix settings", "load_factor", f.prefix.LoadFactor,
			"min_match_blocks", f.prefix.MinMatchBlocks, "index_blocks", f.prefix.IndexBlocks)
	}
	return cfg, nil
}

// serve runs the HTTP server until ctx ends, then lets running requests
// finish (up to 10 s) before returning.
func serve(ctx context.Context, addr string, h http.Handler) error {
	srv := &http.Server{
		Addr:    addr,
		Handler: h,
		// No WriteTimeout: streamed responses can run for minutes.
		ReadHeaderTimeout: 10 * time.Second,
	}
	// Shutdown makes ListenAndServe return at once, so wait on `drained`
	// for running requests to finish (or the timeout to pass).
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-drained
	return nil
}

// newTracker sets up health tracking, and its metrics, for the pool.
func newTracker(backends []*router.Backend, interval time.Duration, rt router.Router, met *metrics.Metrics, log *slog.Logger) *health.Tracker {
	hcfg := health.Config{Interval: interval, Logger: log, OnRemove: met.ForgetBackend}
	// A backend that went down or left has probably lost its cache, so the
	// prefix policy should stop sending requests there for cache reuse.
	if p, ok := rt.(*router.PrefixAware); ok {
		hcfg.OnDown = p.Index().Remove
	}
	tracker := health.New(backends, hcfg)
	met.BackendUp(tracker.States)
	met.GaugeFunc("gateway_backends", "Backends in the pool, usable or not.", func() float64 { return float64(tracker.Len()) })
	return tracker
}

// addPrefixMetrics exports how the prefix policy made its choices.
func addPrefixMetrics(met *metrics.Metrics, rt router.Router) {
	p, ok := rt.(*router.PrefixAware)
	if !ok {
		return
	}
	for name, get := range map[string]func(router.Decisions) int{
		"match":     func(d router.Decisions) int { return d.Match },
		"hashed":    func(d router.Decisions) int { return d.Hashed },
		"no_blocks": func(d router.Decisions) int { return d.NoBlocks },
		"overruled": func(d router.Decisions) int { return d.Overruled },
	} {
		met.CounterFunc("gateway_prefix_decisions_total",
			"How the prefix policy chose: followed a cache match, placed by hash, prompt too short, or best match overruled by the load limit.",
			map[string]string{"decision": name}, func() float64 { return float64(get(p.Decisions())) })
	}
	// The policy's guess at the cache hit rate (expected / sent), to set
	// against what the backends report.
	met.CounterFunc("gateway_prefix_blocks_total",
		"Full prompt blocks the prefix policy sent to backends.",
		nil, func() float64 { return float64(p.Estimate().Blocks) })
	met.CounterFunc("gateway_prefix_expected_cached_blocks_total",
		"Of those, blocks the prefix index expected the chosen backend to have cached.",
		nil, func() float64 { return float64(p.Estimate().CachedBlocks) })
}

// newRouter builds the routing policy named on the command line.
func newRouter(name string, pcfg router.PrefixConfig) (router.Router, error) {
	switch name {
	case "roundrobin":
		return router.NewRoundRobin(), nil
	case "leastload-requests":
		return router.NewLeastLoaded(router.InFlightRequests), nil
	case "leastload-tokens":
		return router.NewLeastLoaded(router.InFlightTokens), nil
	case "prefix":
		if pcfg.LoadFactor < 1 {
			return nil, fmt.Errorf("-load-factor must be at least 1")
		}
		return router.NewPrefixAware(pcfg), nil
	}
	return nil, fmt.Errorf("unknown policy %q", name)
}

// parseBackends parses "url,url" or "id=url,id=url", keeping the order
// given (some policies depend on it).
func parseBackends(s string) ([]*router.Backend, error) {
	if strings.TrimSpace(s) == "" {
		return nil, errors.New("at least one backend is required")
	}
	var out []*router.Backend
	seen := map[string]bool{}
	for _, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		id, rawURL, hasID := strings.Cut(item, "=")
		if !hasID {
			rawURL = item
		}
		u, err := url.Parse(rawURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return nil, fmt.Errorf("backend %q: want a URL like http://host:port", item)
		}
		if !hasID {
			id = u.Host
		}
		if seen[id] {
			return nil, fmt.Errorf("duplicate backend id %q", id)
		}
		seen[id] = true
		out = append(out, &router.Backend{ID: id, URL: strings.TrimSuffix(rawURL, "/")})
	}
	return out, nil
}
