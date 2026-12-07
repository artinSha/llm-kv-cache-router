// Package fakebackend is a stand-in for an LLM inference server. It speaks
// the OpenAI API and fakes the timing of a real server, including a prefix
// cache, so routing can be developed and tested without GPUs.
package fakebackend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
	"github.com/artinSha/llm-kv-cache-router/internal/prefix"
	"github.com/artinSha/llm-kv-cache-router/internal/tokenize"
)

// Config sets the fake server's speed and capacity. A request's timing is:
//
//	time to first token = waiting for a free slot + PrefillPerToken × prompt tokens not in the cache
//	total time          = time to first token + DecodePerToken × (output tokens − 1)
//
// The default speeds are rough guesses for a small model on one GPU.
type Config struct {
	Model            string
	BlockSize        int           // tokens per cache block
	CacheBlocks      int           // cache size in blocks (0 = no cache)
	PrefillPerToken  time.Duration // time to read one uncached prompt token
	DecodePerToken   time.Duration // time to generate one output token
	MaxConcurrency   int           // requests served at once; the rest wait
	DefaultMaxTokens int           // output length when a request sets none
	Seed             uint64        // makes injected failures repeatable
}

// DefaultConfig returns settings for local development.
func DefaultConfig() Config {
	return Config{
		Model:            "fake-model",
		BlockSize:        prefix.DefaultBlockSize,
		CacheBlocks:      8192, // 131k tokens
		PrefillPerToken:  100 * time.Microsecond,
		DecodePerToken:   10 * time.Millisecond,
		MaxConcurrency:   16,
		DefaultMaxTokens: 64,
	}
}

// Server is the fake inference server.
//
// It is simpler than a real one in two deliberate ways:
//   - Requests only affect each other by waiting for a free slot. (Real
//     servers also get slower per request as they handle more at once.)
//   - A prompt counts as cached as soon as its request starts.
//
// Every reply is exactly the requested length, so runs are repeatable.
type Server struct {
	cfg     Config
	cacheMu sync.Mutex
	cache   *prefix.LRU
	slots   chan struct{} // holds one entry per running request, up to MaxConcurrency
	nextID  atomic.Uint64
	faults  *faultState
	stats   stats
}

// New returns a server with the given config.
func New(cfg Config) *Server {
	return &Server{
		cfg:    cfg,
		cache:  prefix.NewLRU(cfg.CacheBlocks),
		slots:  make(chan struct{}, max(cfg.MaxConcurrency, 1)),
		faults: newFaultState(cfg.Seed),
	}
}

// Handler returns the HTTP routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", s.handleChat)
	mux.HandleFunc("POST /v1/completions", s.handleCompletion)
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /stats", s.handleStats)
	mux.HandleFunc("GET /metrics", s.handleMetrics)
	mux.HandleFunc("POST /reset_prefix_cache", s.handleResetCache)
	mux.HandleFunc("GET /admin/faults", s.handleFaults)
	mux.HandleFunc("PUT /admin/faults", s.handleFaults)
	return mux
}

// request is what the server needs from either endpoint's request body.
type request struct {
	chat         bool // chat format (/v1/chat/completions) or plain text (/v1/completions)
	model        string
	prompt       string
	maxTokens    int
	stream       bool
	includeUsage bool
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var req openai.ChatCompletionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		openai.WriteError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	if len(req.Messages) == 0 {
		openai.WriteError(w, http.StatusBadRequest, "invalid_request_error", "messages must not be empty")
		return
	}
	s.serve(w, r, request{
		chat:         true,
		model:        req.Model,
		prompt:       openai.RenderChat(&req),
		maxTokens:    req.OutputLimit(),
		stream:       req.Stream,
		includeUsage: req.StreamOptions != nil && req.StreamOptions.IncludeUsage,
	})
}

func (s *Server) handleCompletion(w http.ResponseWriter, r *http.Request) {
	var req openai.CompletionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		openai.WriteError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	maxTokens := 0
	if req.MaxTokens != nil {
		maxTokens = *req.MaxTokens
	}
	s.serve(w, r, request{
		model:        req.Model,
		prompt:       req.Prompt,
		maxTokens:    maxTokens,
		stream:       req.Stream,
		includeUsage: req.StreamOptions != nil && req.StreamOptions.IncludeUsage,
	})
}

// serve runs one request: wait for a slot, then reply all at once or
// streamed token by token.
func (s *Server) serve(w http.ResponseWriter, r *http.Request, req request) {
	j, err := s.start(r.Context(), req)
	if errors.Is(err, errInjected) {
		openai.WriteError(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	if err != nil {
		return // the client left while waiting; nobody to answer
	}
	defer j.release()

	if req.stream {
		j.stream(r.Context(), w, req.includeUsage)
		return
	}
	if sleepUntil(r.Context(), j.tokenReadyAt(j.outputTokens-1)) != nil {
		return
	}
	openai.WriteJSON(w, http.StatusOK, j.fullResponse())
}

// errInjected is returned for requests failed on purpose (see faults.go).
var errInjected = errors.New("injected failure")

// start waits for a free slot, checks the cache and works out when each
// output token will be ready. The caller must call job.release when done.
func (s *Server) start(ctx context.Context, req request) (*job, error) {
	s.stats.requests.Add(1)
	if s.faults.shouldFail() {
		s.stats.injectedErrors.Add(1)
		return nil, errInjected
	}

	tokens := tokenize.Tokenize(req.prompt)
	hashes := prefix.BlockHashes(tokens, s.cfg.BlockSize)

	s.stats.waiting.Add(1)
	select {
	case s.slots <- struct{}{}:
		s.stats.waiting.Add(-1)
	case <-ctx.Done():
		s.stats.waiting.Add(-1)
		return nil, ctx.Err()
	}

	s.cacheMu.Lock()
	cached := s.cache.Match(hashes) * s.cfg.BlockSize
	s.cache.Add(hashes)
	s.cacheMu.Unlock()
	s.stats.promptTokens.Add(int64(len(tokens)))
	s.stats.cachedTokens.Add(int64(cached))

	slow := s.faults.get().SlowFactor
	prefill := time.Duration(float64(len(tokens)-cached) * float64(s.cfg.PrefillPerToken) * slow)
	now := time.Now()

	j := &job{
		chat:         req.chat,
		id:           fmt.Sprintf("fake-%d", s.nextID.Add(1)),
		model:        req.model,
		created:      now.Unix(),
		promptTokens: len(tokens),
		cachedTokens: cached,
		outputTokens: req.maxTokens,
		firstToken:   now.Add(prefill),
		decode:       time.Duration(float64(s.cfg.DecodePerToken) * slow),
		release:      func() { <-s.slots },
	}
	if j.model == "" {
		j.model = s.cfg.Model
	}
	if j.outputTokens <= 0 {
		j.outputTokens = s.cfg.DefaultMaxTokens
	}
	return j, nil
}

// sleepUntil waits until t, or returns ctx's error if ctx ends first.
// Waiting until a fixed time (rather than for a duration) keeps small
// timer delays from adding up over many tokens.
func sleepUntil(ctx context.Context, t time.Time) error {
	timer := time.NewTimer(time.Until(t))
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
