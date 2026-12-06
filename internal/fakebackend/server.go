package fakebackend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
	"github.com/artinSha/llm-kv-cache-router/internal/prefix"
	"github.com/artinSha/llm-kv-cache-router/internal/tokenize"
)

// Config sets the fake backend's cost model and capacity.
//
// Latency follows:
//
//	TTFT     ≈ queue wait + PrefillPerToken × uncached_prompt_tokens
//	duration ≈ TTFT + DecodePerToken × (output_tokens − 1)
//
// The defaults are placeholders of roughly the right magnitude for a small
// model on one GPU. Milestone 6 calibrates them against real vLLM.
type Config struct {
	Model string
	// BlockSize is the number of tokens per cache block.
	BlockSize int
	// CacheBlocks is the prefix cache capacity in blocks. 0 disables it.
	CacheBlocks int
	// PrefillPerToken is the time to process one uncached prompt token.
	PrefillPerToken time.Duration
	// DecodePerToken is the time to generate one output token.
	DecodePerToken time.Duration
	// MaxConcurrency is how many requests run at once. Others wait in a
	// queue, which is where overload shows up as rising TTFT.
	MaxConcurrency int
	// DefaultMaxTokens is the output length when a request sets none.
	DefaultMaxTokens int
	// Seed makes fault injection reproducible.
	Seed uint64
}

// DefaultConfig returns a config suitable for local development.
func DefaultConfig() Config {
	return Config{
		Model:            "fake-model",
		BlockSize:        prefix.DefaultBlockSize,
		CacheBlocks:      8192, // 131k tokens at 16 tokens/block
		PrefillPerToken:  100 * time.Microsecond,
		DecodePerToken:   10 * time.Millisecond,
		MaxConcurrency:   16,
		DefaultMaxTokens: 64,
	}
}

// Server is a fake OpenAI-compatible inference server.
//
// Simplifications compared to a real engine, kept on purpose:
//   - Requests don't slow each other down beyond the concurrency limit. A
//     real engine batches requests, so decode gets slower as the batch
//     grows. Here, load shows up only as queueing for a slot.
//   - A request's blocks count as cached as soon as it starts, not when
//     prefill finishes, so a duplicate request arriving during prefill
//     already gets a hit.
//
// Every response has exactly the requested number of output tokens, so
// runs are reproducible.
type Server struct {
	cfg   Config
	cache *BlockCache
	// slots is a counting semaphore of size MaxConcurrency.
	slots  chan struct{}
	nextID atomic.Uint64
	faults *faultState
	stats  stats
}

// New returns a server with the given config.
func New(cfg Config) *Server {
	return &Server{
		cfg:    cfg,
		cache:  NewBlockCache(cfg.CacheBlocks),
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
	mux.HandleFunc("GET /admin/faults", s.handleFaults)
	mux.HandleFunc("PUT /admin/faults", s.handleFaults)
	return mux
}

// job is one admitted request with its simulated timing worked out.
type job struct {
	id           string
	model        string
	created      int64
	promptTokens int
	cachedTokens int
	outputTokens int
	// firstToken is when the first output token is ready. Token i is
	// ready at firstToken + i*decode.
	firstToken time.Time
	decode     time.Duration
	release    func()
}

func (j *job) tokenReadyAt(i int) time.Time {
	return j.firstToken.Add(time.Duration(i) * j.decode)
}

func (j *job) usage() *openai.Usage {
	return &openai.Usage{
		PromptTokens:        j.promptTokens,
		CompletionTokens:    j.outputTokens,
		TotalTokens:         j.promptTokens + j.outputTokens,
		PromptTokensDetails: &openai.PromptTokensDetails{CachedTokens: j.cachedTokens},
	}
}

// errInjected marks a request failed on purpose by fault injection.
var errInjected = errors.New("injected failure")

// admit waits for a free slot, checks the prefix cache and works out when
// each token will be ready. The caller must call job.release when done.
//
// It returns errInjected if fault injection fails the request, or the
// context's error if the client went away while queued.
func (s *Server) admit(ctx context.Context, model, prompt string, maxTokens int) (*job, error) {
	s.stats.requests.Add(1)
	if s.faults.shouldFail() {
		s.stats.injectedErrors.Add(1)
		return nil, errInjected
	}

	tokens := tokenize.Tokenize(prompt)
	hashes := prefix.BlockHashes(tokens, s.cfg.BlockSize)
	if maxTokens <= 0 {
		maxTokens = s.cfg.DefaultMaxTokens
	}

	s.stats.waiting.Add(1)
	select {
	case s.slots <- struct{}{}:
		s.stats.waiting.Add(-1)
	case <-ctx.Done():
		s.stats.waiting.Add(-1)
		return nil, ctx.Err()
	}

	hit := s.cache.Access(hashes)
	cached := hit * s.cfg.BlockSize
	uncached := len(tokens) - cached
	s.stats.promptTokens.Add(int64(len(tokens)))
	s.stats.cachedTokens.Add(int64(cached))
	slow := s.faults.get().SlowFactor
	prefill := time.Duration(float64(uncached) * float64(s.cfg.PrefillPerToken) * slow)
	decode := time.Duration(float64(s.cfg.DecodePerToken) * slow)

	if model == "" {
		model = s.cfg.Model
	}
	now := time.Now()
	return &job{
		id:           fmt.Sprintf("fake-%d", s.nextID.Add(1)),
		model:        model,
		created:      now.Unix(),
		promptTokens: len(tokens),
		cachedTokens: cached,
		outputTokens: maxTokens,
		firstToken:   now.Add(prefill),
		decode:       decode,
		release:      func() { <-s.slots },
	}, nil
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var req openai.ChatCompletionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	if len(req.Messages) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "messages must not be empty")
		return
	}

	j, err := s.admit(r.Context(), req.Model, openai.RenderChat(&req), req.OutputLimit())
	if err != nil {
		writeAdmitError(w, err)
		return
	}
	defer j.release()

	if req.Stream {
		s.streamChat(w, r, j, req.StreamOptions != nil && req.StreamOptions.IncludeUsage)
		return
	}
	if err := sleepUntil(r.Context(), j.tokenReadyAt(j.outputTokens-1)); err != nil {
		return
	}
	writeJSON(w, http.StatusOK, openai.ChatCompletion{
		ID:      j.id,
		Object:  "chat.completion",
		Created: j.created,
		Model:   j.model,
		Choices: []openai.ChatChoice{{
			Message:      openai.ResponseText{Role: "assistant", Content: outputText(j.outputTokens)},
			FinishReason: "length",
		}},
		Usage: j.usage(),
	})
}

func (s *Server) handleCompletion(w http.ResponseWriter, r *http.Request) {
	var req openai.CompletionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	maxTokens := 0
	if req.MaxTokens != nil {
		maxTokens = *req.MaxTokens
	}

	j, err := s.admit(r.Context(), req.Model, req.Prompt, maxTokens)
	if err != nil {
		writeAdmitError(w, err)
		return
	}
	defer j.release()

	if req.Stream {
		s.streamCompletion(w, r, j, req.StreamOptions != nil && req.StreamOptions.IncludeUsage)
		return
	}
	if err := sleepUntil(r.Context(), j.tokenReadyAt(j.outputTokens-1)); err != nil {
		return
	}
	finish := "length"
	writeJSON(w, http.StatusOK, openai.Completion{
		ID:      j.id,
		Object:  "text_completion",
		Created: j.created,
		Model:   j.model,
		Choices: []openai.CompletionChoice{{Text: outputText(j.outputTokens), FinishReason: &finish}},
		Usage:   j.usage(),
	})
}

// sleepUntil waits until t or until ctx is cancelled. Sleeping until an
// absolute time, not for a duration, stops small timer delays from adding
// up across many tokens.
func sleepUntil(ctx context.Context, t time.Time) error {
	d := time.Until(t)
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// fillerWords make up the fake output. One word per output token.
var fillerWords = []string{"lorem", "ipsum", "dolor", "sit", "amet", "consectetur", "adipiscing", "elit"}

func outputToken(i int) string {
	return fillerWords[i%len(fillerWords)] + " "
}

func outputText(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(outputToken(i))
	}
	return b.String()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeAdmitError answers a request that admit rejected. If the client is
// already gone there is nobody to answer, and nothing is written.
func writeAdmitError(w http.ResponseWriter, err error) {
	if errors.Is(err, errInjected) {
		writeError(w, http.StatusInternalServerError, "server_error", err.Error())
	}
}

func writeError(w http.ResponseWriter, status int, typ, msg string) {
	writeJSON(w, status, openai.ErrorResponse{Error: openai.ErrorDetail{Message: msg, Type: typ}})
}
