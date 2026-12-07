package main

import (
	"io"
	"math"
	"math/rand/v2"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/fakebackend"
)

func TestFitLine(t *testing.T) {
	a, b := fitLine([]float64{1, 2, 3, 4}, []float64{5, 7, 9, 11}) // y = 3 + 2x
	if math.Abs(a-3) > 1e-9 || math.Abs(b-2) > 1e-9 {
		t.Fatalf("a=%v b=%v", a, b)
	}
}

func TestRequestSize(t *testing.T) {
	cfg := config{model: "m"}
	rng := rand.New(rand.NewPCG(1, 2))
	for _, size := range []int{50, 1000, 8000} {
		if _, n := cfg.request(rng, size, 1); n != size {
			t.Errorf("asked for %d tokens, got %d", size, n)
		}
	}
}

// Against a fake backend with known costs, calibrate recovers them.
func TestRecoversFakeBackendCosts(t *testing.T) {
	if testing.Short() {
		t.Skip("takes a few seconds")
	}
	fc := fakebackend.DefaultConfig()
	fc.PrefillPerToken, fc.DecodePerToken = 50*time.Microsecond, 2*time.Millisecond
	srv := httptest.NewServer(fakebackend.New(fc).Handler())
	defer srv.Close()

	cfg := config{backend: srv.URL, model: "fake-model", sizes: []int{500, 1000, 2000, 4000}, repeats: 2,
		concurrency: []int{1, 4}, decodeTokens: 50, ignoreEOS: true, seed: 1, timeout: time.Minute,
		progress: io.Discard, decodePromptSize: 100}
	s := summarize(measure(cfg), cfg)
	t.Logf("%+v", s)

	near := func(name string, got, want, tol float64) {
		if math.Abs(got-want) > tol {
			t.Errorf("%s = %v, want %v ± %v", name, got, want, tol)
		}
	}
	if s.Errors != 0 {
		t.Fatalf("%d errors", s.Errors)
	}
	near("per-token prefill (us)", s.Prefill.PerTokenUs, 50, 5)
	near("fixed cost (ms)", s.Prefill.FixedMs, 0, 5)
	near("real tokens per estimated", s.Prefill.RealTokensPerEstimated, 1, 0.001)
	near("decode at 1 (ms)", s.DecodeMsPerToken[1], 2, 0.3)
	near("decode at 4 (ms)", s.DecodeMsPerToken[4], 2, 0.3) // the fake backend doesn't slow down with company
	if s.Prefill.WarmMs[4000] > s.Prefill.ColdMs[4000]/10 {
		t.Errorf("cached 4000-token prompt took %v ms, cold %v ms", s.Prefill.WarmMs[4000], s.Prefill.ColdMs[4000])
	}
}
