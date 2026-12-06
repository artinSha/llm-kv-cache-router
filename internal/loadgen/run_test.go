package loadgen

import (
	"context"
	"testing"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/fakebackend"
	"github.com/artinSha/llm-kv-cache-router/internal/trace"
)

func smallTrace(t *testing.T) []trace.Record {
	t.Helper()
	cfg := trace.DefaultGenConfig()
	cfg.Sessions = 10
	cfg.ConcurrentSessions = 4
	cfg.SystemPromptTokens = 300
	cfg.ToolsTokens = 100
	cfg.MaxTokens = 4
	recs, err := trace.Generate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

func TestRunReplaysWholeTrace(t *testing.T) {
	cfg := fakebackend.DefaultConfig()
	cfg.PrefillPerToken, cfg.DecodePerToken = 0, time.Millisecond
	srv := fakeServer(t, cfg)

	recs := smallTrace(t)
	start := time.Now()
	results := Run(context.Background(), Config{
		BaseURL: srv.URL, Records: recs, Rate: 500, Seed: 1, Warmup: 5,
	})
	elapsed := time.Since(start)

	if len(results) != len(recs) {
		t.Fatalf("got %d results for %d records", len(results), len(recs))
	}
	for i, r := range results {
		if !r.OK() {
			t.Fatalf("request %d failed: %s", i, r.Err)
		}
		if r.Index != recs[i].Index {
			t.Fatalf("result %d is for record %d", i, r.Index)
		}
		if r.Warmup != (i < 5) {
			t.Fatalf("result %d warmup = %v", i, r.Warmup)
		}
	}
	// One backend sees every turn of every session, so later turns hit.
	cached := 0
	for _, r := range results {
		cached += r.CachedTokens
	}
	if cached == 0 {
		t.Error("no cached tokens reported")
	}
	// At 500 req/s, ~100 requests should take roughly 0.2s, not seconds.
	if elapsed > 3*time.Second {
		t.Errorf("run took %v", elapsed)
	}
}

// Requests beyond MaxInFlight are dropped, not delayed.
func TestRunDropsAtMaxInFlight(t *testing.T) {
	cfg := fakebackend.DefaultConfig()
	cfg.PrefillPerToken, cfg.DecodePerToken = 0, 100*time.Millisecond
	srv := fakeServer(t, cfg)

	recs := smallTrace(t)[:20]
	results := Run(context.Background(), Config{
		BaseURL: srv.URL, Records: recs, Rate: 10000, Seed: 1, MaxInFlight: 2,
	})
	dropped := 0
	for _, r := range results {
		if r.Err == ErrDropped {
			dropped++
		}
	}
	if dropped == 0 {
		t.Fatal("expected drops with MaxInFlight 2 and a burst of 20 requests")
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	cfg := fakebackend.DefaultConfig()
	cfg.PrefillPerToken, cfg.DecodePerToken = 0, 0
	srv := fakeServer(t, cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	// At 10 req/s, ~2-3 requests fit in 200ms.
	results := Run(ctx, Config{BaseURL: srv.URL, Records: smallTrace(t), Rate: 10, Seed: 1})
	if len(results) == 0 || len(results) > 6 {
		t.Fatalf("got %d results after cancelling", len(results))
	}
}
