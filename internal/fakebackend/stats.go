package fakebackend

import (
	"net/http"
	"sync/atomic"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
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
