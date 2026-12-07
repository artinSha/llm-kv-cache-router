package fakebackend

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// metric reads one counter from /metrics.
func metric(t *testing.T, srv *httptest.Server, name string) int64 {
	t.Helper()
	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	for _, line := range strings.Split(string(body), "\n") {
		var v int64
		if _, err := fmt.Sscanf(line, name+" %d", &v); err == nil {
			return v
		}
	}
	t.Fatalf("%s not in /metrics:\n%s", name, body)
	return 0
}

// /metrics counts prompt tokens and cache hits under vLLM's names, and
// /reset_prefix_cache empties the cache but not the counters.
func TestMetricsAndResetCache(t *testing.T) {
	srv := httptest.NewServer(New(testConfig()).Handler())
	defer srv.Close()
	const queries, hits = "vllm:prefix_cache_queries_total", "vllm:prefix_cache_hits_total"

	post(t, srv, "/v1/chat/completions", chatBody("a", ""))
	if metric(t, srv, queries) == 0 || metric(t, srv, hits) != 0 {
		t.Fatalf("first request: queries %d hits %d", metric(t, srv, queries), metric(t, srv, hits))
	}
	post(t, srv, "/v1/chat/completions", chatBody("a", ""))
	afterRepeat := metric(t, srv, hits)
	if afterRepeat == 0 {
		t.Fatal("repeated prompt found nothing in the cache")
	}

	if resp := post(t, srv, "/reset_prefix_cache", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("reset: status %d", resp.StatusCode)
	}
	post(t, srv, "/v1/chat/completions", chatBody("a", ""))
	if got := metric(t, srv, hits); got != afterRepeat {
		t.Fatalf("after reset the prompt was still cached: hits %d -> %d", afterRepeat, got)
	}
}
