package fakebackend

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
)

// readSSE returns the data payload of every event in the response.
func readSSE(t *testing.T, resp *http.Response) []string {
	t.Helper()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q, want text/event-stream", ct)
	}
	var events []string
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if data, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			events = append(events, data)
		}
	}
	return events
}

func TestChatStreaming(t *testing.T) {
	srv := httptest.NewServer(New(testConfig()).Handler())
	defer srv.Close()

	body := chatBody("hi", `"stream":true,"stream_options":{"include_usage":true}`)
	events := readSSE(t, post(t, srv, "/v1/chat/completions", body))

	// 5 content chunks + 1 usage chunk + [DONE].
	if len(events) != 7 {
		t.Fatalf("got %d events, want 7: %v", len(events), events)
	}
	if events[6] != "[DONE]" {
		t.Errorf("last event %q, want [DONE]", events[6])
	}

	var text strings.Builder
	for i, e := range events[:5] {
		var c openai.ChatCompletionChunk
		if err := json.Unmarshal([]byte(e), &c); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
		d := c.Choices[0]
		if (i == 0) != (d.Delta.Role == "assistant") {
			t.Errorf("event %d: role %q; only the first chunk should carry it", i, d.Delta.Role)
		}
		if (i == 4) != (d.FinishReason != nil) {
			t.Errorf("event %d: finish_reason %v; only the last chunk should set it", i, d.FinishReason)
		}
		text.WriteString(d.Delta.Content)
	}
	if text.String() != outputText(5) {
		t.Errorf("streamed text %q, want %q", text.String(), outputText(5))
	}

	var usage openai.ChatCompletionChunk
	json.Unmarshal([]byte(events[5]), &usage)
	if usage.Usage == nil || usage.Usage.CompletionTokens != 5 || usage.Choices == nil {
		t.Errorf("bad usage chunk: %s", events[5])
	}
}

func TestStreamingWithoutUsage(t *testing.T) {
	srv := httptest.NewServer(New(testConfig()).Handler())
	defer srv.Close()
	events := readSSE(t, post(t, srv, "/v1/completions",
		`{"prompt":"hello","max_tokens":3,"stream":true}`))
	if len(events) != 4 || events[3] != "[DONE]" {
		t.Fatalf("events = %v, want 3 chunks then [DONE]", events)
	}
	var c openai.Completion
	json.Unmarshal([]byte(events[0]), &c)
	if c.Object != "text_completion" || c.Choices[0].Text == "" {
		t.Errorf("bad completion chunk: %s", events[0])
	}
}

// Tokens should be paced by the decode cost, with the first one arriving
// well before the end of the response.
func TestStreamingPacesTokens(t *testing.T) {
	cfg := testConfig()
	cfg.DecodePerToken = 20 * time.Millisecond
	srv := httptest.NewServer(New(cfg).Handler())
	defer srv.Close()

	start := time.Now()
	resp := post(t, srv, "/v1/completions", `{"prompt":"x","max_tokens":6,"stream":true}`)
	sc := bufio.NewScanner(resp.Body)
	var first, last time.Duration
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "data: ") {
			if first == 0 {
				first = time.Since(start)
			}
			last = time.Since(start)
		}
	}
	// 5 decode steps of 20ms between first and last token.
	if gap := last - first; gap < 90*time.Millisecond {
		t.Errorf("first-to-last token gap %v, want ~100ms", gap)
	}
}

// A client that disconnects mid-stream must free its slot quickly.
func TestStreamingClientDisconnectFreesSlot(t *testing.T) {
	cfg := testConfig()
	cfg.MaxConcurrency = 1
	cfg.DecodePerToken = 50 * time.Millisecond
	srv := httptest.NewServer(New(cfg).Handler())
	defer srv.Close()

	// Start a request that would take ~5s, read one event, then hang up.
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/v1/completions",
		strings.NewReader(`{"prompt":"x","max_tokens":100,"stream":true}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bufio.NewReader(resp.Body).ReadString('\n')
	cancel()
	resp.Body.Close()

	// The only slot should free up long before the first request would
	// have finished.
	start := time.Now()
	post(t, srv, "/v1/completions", `{"prompt":"y","max_tokens":1}`)
	if waited := time.Since(start); waited > time.Second {
		t.Errorf("second request waited %v; slot not released on disconnect", waited)
	}
}
