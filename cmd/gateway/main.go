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
	addr := flag.String("addr", ":8000", "listen address")
	backendsFlag := flag.String("backends", "",
		"comma-separated backends, each URL or id=URL (id defaults to host:port)")
	backendsDNS := flag.String("backends-dns", "",
		"find backends by DNS instead: name:port, one backend per address (e.g. a Kubernetes headless Service)")
	dnsInterval := flag.Duration("dns-interval", 5*time.Second, "with -backends-dns: time between lookups")
	policy := flag.String("policy", "roundrobin", "routing policy: roundrobin, leastload-requests, leastload-tokens, prefix")
	blockSize := flag.Int("block-size", prefix.DefaultBlockSize, "tokens per prefix block; match the backends' cache block size")
	pcfg := router.DefaultPrefixConfig()
	flag.Float64Var(&pcfg.LoadFactor, "load-factor", pcfg.LoadFactor,
		"prefix policy: how far above average load a backend may go (>= 1); higher favours cache reuse")
	flag.IntVar(&pcfg.MinMatchBlocks, "min-match-blocks", pcfg.MinMatchBlocks, "prefix policy: shortest cache match to follow, in blocks")
	flag.IntVar(&pcfg.IndexBlocks, "index-blocks", pcfg.IndexBlocks, "prefix policy: assumed cache size per backend, in blocks")

	apiKeys := flag.String("api-keys", "", "require API keys: key=tenant,key=tenant (default: accept all)")
	rateLimit := flag.Float64("rate-limit", 0, "requests per second allowed per tenant (0 = no limit)")
	rateBurst := flag.Int("rate-burst", 10, "requests a tenant may send at once before -rate-limit applies")
	maxRunning := flag.Int("max-running", 0, "most requests at the backends at once; more wait in line (0 = no limit)")
	perBackend := flag.Int("max-running-per-backend", 0,
		"like -max-running, but this many per backend in the pool, following it as it changes")
	maxQueue := flag.Int("max-queue", 256, "with -max-running: most requests waiting; beyond this, 429")
	healthInterval := flag.Duration("health-interval", time.Second, "time between backend health checks (0 = no health checks or circuit breaker)")
	retries := flag.Int("retries", 1, "other backends to try when one can't be reached")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	fail := func(msg string, args ...any) {
		log.Error(msg, args...)
		os.Exit(2)
	}

	if (*backendsFlag == "") == (*backendsDNS == "") {
		fail("give exactly one of -backends or -backends-dns")
	}
	if *maxRunning > 0 && *perBackend > 0 {
		fail("give at most one of -max-running and -max-running-per-backend")
	}
	var (
		backends []*router.Backend
		lookup   discovery.LookupFunc
		err      error
	)
	if *backendsDNS != "" {
		if *healthInterval <= 0 {
			fail("-backends-dns needs health checks (-health-interval > 0)")
		}
		lookup, err = discovery.DNS(*backendsDNS)
	} else {
		backends, err = parseBackends(*backendsFlag)
	}
	if err != nil {
		fail("invalid backends", "err", err)
	}
	rt, err := newRouter(*policy, pcfg)
	if err != nil {
		fail("invalid -policy", "err", err)
	}

	tenants, err := admission.ParseTenants(*apiKeys)
	if err != nil {
		fail("invalid -api-keys", "err", err)
	}
	met := metrics.New()
	cfg := api.Config{
		Router:      rt,
		Backends:    backends,
		BlockSize:   *blockSize,
		Logger:      log,
		Metrics:     met,
		Tenants:     tenants,
		MaxAttempts: 1 + max(*retries, 0),
	}
	if *rateLimit > 0 {
		cfg.Limiter = admission.NewRateLimiter(*rateLimit, *rateBurst)
	}
	switch {
	case *maxRunning > 0:
		cfg.Queue = admission.NewQueue(*maxRunning, *maxQueue)
	case *perBackend > 0:
		cfg.Queue = admission.NewQueue(*perBackend*len(backends), *maxQueue)
	}
	addPrefixMetrics(met, rt)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *healthInterval > 0 {
		tracker := newTracker(backends, *healthInterval, rt, met, log)
		cfg.Health = tracker
		go tracker.Run(ctx)
		if lookup != nil {
			go discovery.Watch(ctx, *dnsInterval, lookup, func(bs []*router.Backend) {
				tracker.SetBackends(bs)
				if *perBackend > 0 {
					cfg.Queue.SetMaxRunning(*perBackend * len(bs))
				}
			}, log)
		}
	}
	gw := api.New(cfg)
	srv := &http.Server{
		Addr:    *addr,
		Handler: gw.Handler(),
		// No WriteTimeout: streamed responses can run for minutes.
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Shutdown makes ListenAndServe return at once, so main waits on
	// `drained` for running requests to finish (or the timeout to pass).
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()

	ids := make([]string, len(backends))
	for i, b := range backends {
		ids[i] = b.ID
	}
	log.Info("gateway listening", "addr", *addr, "policy", rt.Name(), "backends", ids, "backends_dns", *backendsDNS,
		"api_keys", tenants.Enabled(), "rate_limit", *rateLimit, "max_running", *maxRunning,
		"max_running_per_backend", *perBackend, "health_interval", *healthInterval, "retries", cfg.MaxAttempts-1)
	if *policy == "prefix" {
		log.Info("prefix settings", "load_factor", pcfg.LoadFactor,
			"min_match_blocks", pcfg.MinMatchBlocks, "index_blocks", pcfg.IndexBlocks)
	}
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("server failed", "err", err)
		os.Exit(1)
	}
	<-drained

	// Record how the prefix policy made its choices, for benchmark notes.
	if p, ok := rt.(*router.PrefixAware); ok {
		d := p.Decisions()
		log.Info("prefix decisions", "match", d.Match, "hashed", d.Hashed,
			"no_blocks", d.NoBlocks, "overruled", d.Overruled)
	}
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
