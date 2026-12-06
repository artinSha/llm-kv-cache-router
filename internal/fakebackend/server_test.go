package fakebackend

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
)

// testConfig has no prefill or decode cost, so tests run instantly unless
// they set costs themselves.
func testConfig() Config {
	cfg := DefaultConfig()
	cfg.PrefillPerToken = 0
	cfg.DecodePerToken = 0
	return cfg
}

func post(t *testing.T, srv *httptest.Server, path, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// A long system prompt so the request spans many 16-token blocks.
var longSystem = strings.Repeat("You are a careful coding agent with shell access. ", 20)

func chatBody(user string, extra string) string {
	b, _ := json.Marshal(map[string]any{
		"model": "m",
		"messages": []map[string]string{
			{"role": "system", "content": longSystem},
			{"role": "user", "content": user},
		},
		"max_tokens": 5,
	})
	if extra != "" {
		b = append(b[:len(b)-1], []byte(","+extra+"}")...)
	}
	return string(b)
}

func TestChatNonStreamingRepeatedPrefixIsCached(t *testing.T) {
	srv := httptest.NewServer(New(testConfig()).Handler())
	defer srv.Close()

	var first, second openai.ChatCompletion
	json.NewDecoder(post(t, srv, "/v1/chat/completions", chatBody("list files", "")).Body).Decode(&first)
	json.NewDecoder(post(t, srv, "/v1/chat/completions", chatBody("read main.go", "")).Body).Decode(&second)

	if first.Usage.CompletionTokens != 5 {
		t.Errorf("completion tokens = %d, want 5", first.Usage.CompletionTokens)
	}
	if got := first.Usage.PromptTokensDetails.CachedTokens; got != 0 {
		t.Errorf("first request cached %d tokens, want 0", got)
	}
	cached := second.Usage.PromptTokensDetails.CachedTokens
	if cached == 0 || cached >= second.Usage.PromptTokens {
		t.Errorf("second request cached %d of %d tokens, want a partial hit",
			cached, second.Usage.PromptTokens)
	}
	if cached%16 != 0 {
		t.Errorf("cached tokens %d not a whole number of blocks", cached)
	}
}

// The prefill cost model: a cached prompt should be measurably faster.
func TestCacheHitReducesLatency(t *testing.T) {
	cfg := testConfig()
	cfg.PrefillPerToken = 200 * time.Microsecond
	srv := httptest.NewServer(New(cfg).Handler())
	defer srv.Close()

	timeIt := func() time.Duration {
		start := time.Now()
		resp := post(t, srv, "/v1/chat/completions", chatBody("hello", ""))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d", resp.StatusCode)
		}
		return time.Since(start)
	}
	cold, warm := timeIt(), timeIt()
	if warm >= cold/2 {
		t.Errorf("warm request %v not much faster than cold %v", warm, cold)
	}
}

func TestCompletionNonStreaming(t *testing.T) {
	srv := httptest.NewServer(New(testConfig()).Handler())
	defer srv.Close()
	resp := post(t, srv, "/v1/completions", `{"prompt":"hello world","max_tokens":3}`)
	var c openai.Completion
	if err := json.NewDecoder(resp.Body).Decode(&c); err != nil {
		t.Fatal(err)
	}
	if c.Object != "text_completion" || c.Usage.CompletionTokens != 3 || c.Choices[0].Text == "" {
		t.Fatalf("unexpected response: %+v", c)
	}
}

func TestBadRequests(t *testing.T) {
	srv := httptest.NewServer(New(testConfig()).Handler())
	defer srv.Close()
	for _, body := range []string{``, `{`, `{"messages":[]}`} {
		resp := post(t, srv, "/v1/chat/completions", body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("body %q: status %d, want 400", body, resp.StatusCode)
		}
	}
}

// When MaxConcurrency is full, new requests wait for a slot.
func TestConcurrencyLimitQueues(t *testing.T) {
	cfg := testConfig()
	cfg.MaxConcurrency = 1
	cfg.DecodePerToken = 20 * time.Millisecond
	srv := httptest.NewServer(New(cfg).Handler())
	defer srv.Close()

	start := time.Now()
	done := make(chan struct{})
	for range 2 {
		go func() {
			resp, err := http.Post(srv.URL+"/v1/completions", "application/json",
				strings.NewReader(`{"prompt":"x","max_tokens":5}`))
			if err == nil {
				resp.Body.Close()
			}
			done <- struct{}{}
		}()
	}
	<-done
	<-done
	// Each request takes ~4 decode steps (80ms); serialized, ~160ms.
	if elapsed := time.Since(start); elapsed < 150*time.Millisecond {
		t.Errorf("two requests with concurrency 1 took %v, expected them to queue", elapsed)
	}
}
