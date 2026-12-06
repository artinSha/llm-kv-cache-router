package loadgen

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/fakebackend"
	"github.com/artinSha/llm-kv-cache-router/internal/trace"
)

func fakeServer(t *testing.T, cfg fakebackend.Config) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(fakebackend.New(cfg).Handler())
	t.Cleanup(srv.Close)
	return srv
}

func record(body string) trace.Record {
	return trace.Record{Index: 3, Kind: trace.KindAgent, Session: "s1", Turn: 2,
		Path: "/v1/chat/completions", Body: json.RawMessage(body)}
}

const streamBody = `{"messages":[{"role":"user","content":"hi there"}],"max_tokens":5,` +
	`"stream":true,"stream_options":{"include_usage":true}}`

func TestSendOneStreamingMeasuresTTFT(t *testing.T) {
	cfg := fakebackend.DefaultConfig()
	cfg.PrefillPerToken = 0
	cfg.DecodePerToken = 40 * time.Millisecond
	srv := fakeServer(t, cfg)

	now := time.Now()
	res := sendOne(context.Background(), http.DefaultClient, srv.URL, record(streamBody), now, now)
	if !res.OK() {
		t.Fatal(res.Err)
	}
	if res.Index != 3 || res.Session != "s1" || res.Turn != 2 || res.Status != 200 {
		t.Errorf("labels not copied: %+v", res)
	}
	if res.OutputTokens != 5 || res.PromptTokens == 0 {
		t.Errorf("tokens: output %d, prompt %d", res.OutputTokens, res.PromptTokens)
	}
	// 4 decode steps after the first token: E2E - TTFT ~ 160ms.
	if res.TTFT <= 0 || res.E2E-res.TTFT < 140*time.Millisecond {
		t.Errorf("TTFT %v, E2E %v", res.TTFT, res.E2E)
	}
}

// Latency is measured from the scheduled time, so a late send counts.
func TestSendOneMeasuresFromScheduledTime(t *testing.T) {
	cfg := fakebackend.DefaultConfig()
	cfg.PrefillPerToken, cfg.DecodePerToken = 0, 0
	srv := fakeServer(t, cfg)

	scheduled := time.Now().Add(-200 * time.Millisecond) // we're 200ms late
	res := sendOne(context.Background(), http.DefaultClient, srv.URL, record(streamBody), scheduled, scheduled)
	if res.SendLag < 200*time.Millisecond || res.TTFT < 200*time.Millisecond {
		t.Errorf("lateness not counted: lag %v, TTFT %v", res.SendLag, res.TTFT)
	}
}

func TestSendOneNonStreaming(t *testing.T) {
	cfg := fakebackend.DefaultConfig()
	cfg.PrefillPerToken, cfg.DecodePerToken = 0, 0
	srv := fakeServer(t, cfg)

	now := time.Now()
	res := sendOne(context.Background(), http.DefaultClient, srv.URL,
		record(`{"messages":[{"role":"user","content":"x"}],"max_tokens":3}`), now, now)
	if !res.OK() || res.OutputTokens != 3 || res.TTFT == 0 {
		t.Fatalf("got %+v", res)
	}
}

func TestSendOneErrors(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"status 500": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", 500)
		},
		"stream error": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n"))
			w.Write([]byte("data: {\"error\":{\"message\":\"backend died\"}}\n\n"))
		},
		"ended without [DONE]": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n"))
		},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(h)
			defer srv.Close()
			now := time.Now()
			res := sendOne(context.Background(), http.DefaultClient, srv.URL, record(streamBody), now, now)
			if res.OK() {
				t.Fatalf("expected an error, got %+v", res)
			}
			if name == "stream error" && !strings.Contains(res.Err, "backend died") {
				t.Errorf("err %q does not carry the stream error", res.Err)
			}
		})
	}
}
