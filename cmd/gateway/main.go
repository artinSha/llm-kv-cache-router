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

	"github.com/artinSha/llm-kv-cache-router/internal/api"
	"github.com/artinSha/llm-kv-cache-router/internal/prefix"
	"github.com/artinSha/llm-kv-cache-router/internal/router"
)

func main() {
	addr := flag.String("addr", ":8000", "listen address")
	backendsFlag := flag.String("backends", "",
		"comma-separated backends, each URL or id=URL (id defaults to host:port)")
	policy := flag.String("policy", "roundrobin", "routing policy: roundrobin, leastload-requests, leastload-tokens, prefix")
	blockSize := flag.Int("block-size", prefix.DefaultBlockSize, "tokens per prefix block; match the backends' cache block size")
	pcfg := router.DefaultPrefixConfig()
	flag.Float64Var(&pcfg.LoadFactor, "load-factor", pcfg.LoadFactor,
		"prefix policy: how far above average load a backend may go (>= 1); higher favours cache reuse")
	flag.IntVar(&pcfg.MinMatchBlocks, "min-match-blocks", pcfg.MinMatchBlocks, "prefix policy: shortest cache match to follow, in blocks")
	flag.IntVar(&pcfg.IndexBlocks, "index-blocks", pcfg.IndexBlocks, "prefix policy: assumed cache size per backend, in blocks")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	fail := func(msg string, args ...any) {
		log.Error(msg, args...)
		os.Exit(2)
	}

	backends, err := parseBackends(*backendsFlag)
	if err != nil {
		fail("invalid -backends", "err", err)
	}
	rt, err := newRouter(*policy, pcfg)
	if err != nil {
		fail("invalid -policy", "err", err)
	}

	gw := api.New(api.Config{
		Router:    rt,
		Backends:  backends,
		BlockSize: *blockSize,
		Logger:    log,
	})
	srv := &http.Server{
		Addr:    *addr,
		Handler: gw.Handler(),
		// No WriteTimeout: streamed responses can run for minutes.
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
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
	log.Info("gateway listening", "addr", *addr, "policy", rt.Name(), "backends", ids)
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
