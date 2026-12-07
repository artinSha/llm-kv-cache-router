package fakebackend

import (
	"fmt"
	"net/http"
	"sync/atomic"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
	"github.com/artinSha/llm-kv-cache-router/internal/prefix"
)

// stats are running totals since the server started, served as JSON on
// /stats. Benchmarks use them to read each server's real cache hit rate.
type stats struct {
	requests       atomic.Int64
	injectedErrors atomic.Int64
	promptTokens   atomic.Int64
	cachedTokens   atomic.Int64
	waiting        atomic.Int64
}

// Stats is the JSON body of GET /stats.
type Stats struct {
	Requests       int64 `json:"requests"`
	InjectedErrors int64 `json:"injected_errors"`
	PromptTokens   int64 `json:"prompt_tokens"`
	CachedTokens   int64 `json:"cached_tokens"`
	// CacheHitRate is CachedTokens / PromptTokens: the share of prompt
	// tokens found in the cache.
	CacheHitRate float64 `json:"cache_hit_rate"`
	CachedBlocks int     `json:"cached_blocks"`
	// Running is how many requests are being served; Waiting is how many
	// wait for a free slot.
	Running int   `json:"running"`
	Waiting int64 `json:"waiting"`
}

func (s *Server) snapshot() Stats {
	st := Stats{
		Requests:       s.stats.requests.Load(),
		InjectedErrors: s.stats.injectedErrors.Load(),
		PromptTokens:   s.stats.promptTokens.Load(),
		CachedTokens:   s.stats.cachedTokens.Load(),
		CachedBlocks:   s.cachedBlocks(),
		Running:        len(s.slots),
		Waiting:        s.stats.waiting.Load(),
	}
	if st.PromptTokens > 0 {
		st.CacheHitRate = float64(st.CachedTokens) / float64(st.PromptTokens)
	}
	return st
}

func (s *Server) handleStats(w http.ResponseWriter, _ *http.Request) {
	openai.WriteJSON(w, http.StatusOK, s.snapshot())
}

func (s *Server) cachedBlocks() int {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	return s.cache.Len()
}

// handleMetrics serves the two prefix-cache counters vLLM has, under
// vLLM's names, in Prometheus' text format: prompt tokens looked up in
// the cache, and how many were found. Benchmarks read the cache hit rate
// from them the same way for both kinds of backend (bench/backend_cache.py).
func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	fmt.Fprintf(w, "# TYPE vllm:prefix_cache_queries counter\nvllm:prefix_cache_queries_total %d\n", s.stats.promptTokens.Load())
	fmt.Fprintf(w, "# TYPE vllm:prefix_cache_hits counter\nvllm:prefix_cache_hits_total %d\n", s.stats.cachedTokens.Load())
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
