package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/artinSha/llm-kv-cache-router/internal/fakebackend"
	"github.com/artinSha/llm-kv-cache-router/internal/trace"
)

func testTrace(t *testing.T) []trace.Record {
	t.Helper()
	cfg := trace.DefaultGenConfig()
	cfg.Sessions, cfg.ToolChoice, cfg.IgnoreEOS = 4, "none", true
	recs, err := trace.Generate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

func fastBackend() http.Handler {
	cfg := fakebackend.DefaultConfig()
	cfg.PrefillPerToken, cfg.DecodePerToken = 0, 0
	return fakebackend.New(cfg).Handler()
}

func runChecks(t *testing.T, h http.Handler) (string, bool) {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	var out bytes.Buffer
	c := &checker{url: srv.URL, client: srv.Client(), out: &out}
	c.run(testTrace(t), 16)
	return out.String(), c.failed
}

func TestFakeBackendPasses(t *testing.T) {
	out, failed := runChecks(t, fastBackend())
	if failed || strings.Contains(out, "WARN") {
		t.Fatalf("checks didn't all pass:\n%s", out)
	}
}

// Without the reset endpoint (vLLM without dev mode) preflight fails and
// says why.
func TestNoResetFails(t *testing.T) {
	inner := fastBackend()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reset_prefix_cache" {
			http.NotFound(w, r)
			return
		}
		inner.ServeHTTP(w, r)
	})
	out, failed := runChecks(t, h)
	if !failed || !strings.Contains(out, "VLLM_SERVER_DEV_MODE=1") {
		t.Fatalf("want a failure naming dev mode, got:\n%s", out)
	}
}

// A server that doesn't report cached_tokens per request (as vLLM may
// not) passes with a warning, using its /metrics counters instead.
func TestCountersFallback(t *testing.T) {
	inner := fastBackend()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inner.ServeHTTP(&stripDetails{w}, r)
	})
	out, failed := runChecks(t, h)
	if failed || !strings.Contains(out, "no per-request cached_tokens") || !strings.Contains(out, "(from /metrics)") {
		t.Fatalf("want a pass using /metrics, got:\n%s", out)
	}
}

// stripDetails removes prompt_tokens_details from everything written.
type stripDetails struct{ http.ResponseWriter }

var detailsRe = regexp.MustCompile(`,"prompt_tokens_details":\{[^}]*\}`)

func (s *stripDetails) Write(b []byte) (int, error) {
	if _, err := s.ResponseWriter.Write(detailsRe.ReplaceAll(b, nil)); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (s *stripDetails) Flush() { s.ResponseWriter.(http.Flusher).Flush() }

func TestCountersParsesVLLMFormat(t *testing.T) {
	const metrics = `# HELP vllm:prefix_cache_queries_total x
# TYPE vllm:prefix_cache_queries_total counter
vllm:prefix_cache_queries_total{engine="0",model_name="m"} 1200.0
vllm:prefix_cache_hits_total{engine="0",model_name="m"} 800.0
vllm:cache_config_info{block_size="16",cache_dtype="auto",num_gpu_blocks="5000"} 1.0
`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(metrics)) }))
	defer srv.Close()
	m := (&checker{url: srv.URL, client: srv.Client()}).counters()
	if m == nil || m.queries != 1200 || m.hits != 800 || m.cacheTokens != 80000 {
		t.Fatalf("got %+v", m)
	}
}

// A server with caching off (it reports cached_tokens: 0) fails, and
// says the prompt wasn't found rather than that hits aren't visible.
func TestNoCacheFails(t *testing.T) {
	cfg := fakebackend.DefaultConfig()
	cfg.PrefillPerToken, cfg.DecodePerToken, cfg.CacheBlocks = 0, 0, 0
	out, failed := runChecks(t, fakebackend.New(cfg).Handler())
	if !failed || !strings.Contains(out, "not found in the cache") {
		t.Fatalf("want a not-found failure, got:\n%s", out)
	}
}
