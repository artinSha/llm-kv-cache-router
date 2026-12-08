// Command fakebackend runs a fake LLM inference server with a simulated
// cache (see package fakebackend).
//
// Example:
//
//	go run ./cmd/fakebackend -addr :8001 -decode-per-token 5ms
//	curl -N localhost:8001/v1/chat/completions -d '{"messages":[{"role":"user","content":"hi"}],"stream":true}'
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/fakebackend"
)

func main() {
	cfg := fakebackend.DefaultConfig()
	addr := flag.String("addr", ":8001", "listen address")
	flag.StringVar(&cfg.Model, "model", cfg.Model, "model name reported in responses")
	flag.IntVar(&cfg.BlockSize, "block-size", cfg.BlockSize, "tokens per cache block")
	flag.IntVar(&cfg.CacheBlocks, "cache-blocks", cfg.CacheBlocks, "prefix cache capacity in blocks (0 disables caching)")
	flag.DurationVar(&cfg.PrefillPerToken, "prefill-per-token", cfg.PrefillPerToken, "time to prefill one uncached prompt token")
	flag.DurationVar(&cfg.DecodePerToken, "decode-per-token", cfg.DecodePerToken, "time to generate one output token")
	flag.IntVar(&cfg.MaxConcurrency, "max-concurrency", cfg.MaxConcurrency, "requests served at once; the rest queue")
	flag.IntVar(&cfg.DefaultMaxTokens, "default-max-tokens", cfg.DefaultMaxTokens, "output tokens when a request sets no limit")
	flag.Uint64Var(&cfg.Seed, "seed", 1, "seed for fault injection")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if cfg.BlockSize < 1 {
		log.Error("block-size must be at least 1")
		os.Exit(2)
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           fakebackend.New(cfg).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// On Ctrl-C or SIGTERM (sent by Docker and Kubernetes), give running
	// requests a few seconds to finish before exiting.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Shutdown makes ListenAndServe return at once, so main waits on
	// `drained` for running requests to finish (or the timeout to pass).
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()

	log.Info("fake backend listening", "addr", *addr, "model", cfg.Model,
		"prefill_per_token", cfg.PrefillPerToken, "decode_per_token", cfg.DecodePerToken,
		"cache_blocks", cfg.CacheBlocks, "max_concurrency", cfg.MaxConcurrency)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("server failed", "err", err)
		os.Exit(1)
	}
	<-drained
}
