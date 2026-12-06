package fakebackend

import (
	"net/http"
	"sync/atomic"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
)

// stats are running totals since the server started. They let a benchmark
// read each backend's real cache hit rate, to compare with the gateway's
// estimate. The gateway will export Prometheus metrics; this is a plain
// JSON snapshot, enough for a test backend.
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
	// tokens that skipped prefill.
	CacheHitRate float64 `json:"cache_hit_rate"`
	CachedBlocks int     `json:"cached_blocks"`
	// Running is how many requests hold a concurrency slot; Waiting is
	// how many are queued for one.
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
