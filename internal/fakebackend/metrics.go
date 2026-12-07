package fakebackend

import (
	"fmt"
	"net/http"
	"sync/atomic"

	"github.com/artinSha/llm-kv-cache-router/internal/prefix"
)

// counters are running totals since the server started.
type counters struct {
	promptTokens atomic.Int64 // prompt tokens looked up in the cache
	cachedTokens atomic.Int64 // ... and found there
}

// handleMetrics serves the two prefix-cache counters vLLM has, under
// vLLM's names, in Prometheus' text format. Benchmarks read the cache hit
// rate from them the same way for both kinds of backend
// (bench/backend_cache.py).
func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	fmt.Fprintf(w, "# TYPE vllm:prefix_cache_queries counter\nvllm:prefix_cache_queries_total %d\n", s.counts.promptTokens.Load())
	fmt.Fprintf(w, "# TYPE vllm:prefix_cache_hits counter\nvllm:prefix_cache_hits_total %d\n", s.counts.cachedTokens.Load())
}

// handleResetCache empties the cache, like vLLM's POST /reset_prefix_cache,
// so a benchmark can start every run cold without restarting the server.
// The counters keep counting, as vLLM's do.
func (s *Server) handleResetCache(w http.ResponseWriter, _ *http.Request) {
	s.cacheMu.Lock()
	s.cache = prefix.NewLRU(s.cfg.CacheBlocks)
	s.cacheMu.Unlock()
	w.WriteHeader(http.StatusOK)
}
