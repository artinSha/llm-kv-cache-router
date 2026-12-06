package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/fakebackend"
	"github.com/artinSha/llm-kv-cache-router/internal/openai"
	"github.com/artinSha/llm-kv-cache-router/internal/router"
)

// startBackends starts n fake backends with no latency unless cfg sets it.
func startBackends(t *testing.T, n int, cfg fakebackend.Config) []*router.Backend {
	t.Helper()
	var out []*router.Backend
	for i := range n {
		srv := httptest.NewServer(fakebackend.New(cfg).Handler())
		t.Cleanup(srv.Close)
		out = append(out, &router.Backend{ID: string(rune('a' + i)), URL: srv.URL})
	}
	return out
}

func zeroCost() fakebackend.Config {
	cfg := fakebackend.DefaultConfig()
	cfg.PrefillPerToken, cfg.DecodePerToken = 0, 0
	return cfg
}

func startGateway(t *testing.T, r router.Router, backends []*router.Backend) *httptest.Server {
	t.Helper()
	gw := New(Config{Router: r, Backends: backends})
	srv := httptest.NewServer(gw.Handler())
	t.Cleanup(srv.Close)
	return srv
}

func postJSON(t *testing.T, url, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

const chatReq = `{"messages":[{"role":"user","content":"hello there"}],"max_tokens":4}`

func TestProxyNonStreamingRoundRobin(t *testing.T) {
	backends := startBackends(t, 3, zeroCost())
	gw := startGateway(t, router.NewRoundRobin(), backends)

	var served []string
	for range 6 {
		resp := postJSON(t, gw.URL+"/v1/chat/completions", chatReq)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d", resp.StatusCode)
		}
		var c openai.ChatCompletion
		if err := json.NewDecoder(resp.Body).Decode(&c); err != nil {
			t.Fatal(err)
		}
		if c.Usage.CompletionTokens != 4 {
			t.Fatalf("completion tokens %d, want 4", c.Usage.CompletionTokens)
		}
		served = append(served, resp.Header.Get(BackendHeader))
	}
	if got := strings.Join(served, ""); got != "abcabc" {
		t.Errorf("routed to %q, want abcabc", got)
	}
}

func TestProxyStreamingPassesEventsThrough(t *testing.T) {
	backends := startBackends(t, 1, zeroCost())
	gw := startGateway(t, router.NewRoundRobin(), backends)

	resp := postJSON(t, gw.URL+"/v1/completions", `{"prompt":"hi","max_tokens":3,"stream":true}`)
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	if n := strings.Count(string(body), "data: "); n != 4 {
		t.Errorf("got %d events, want 3 chunks + [DONE]:\n%s", n, body)
	}
	if !strings.HasSuffix(string(body), "data: [DONE]\n\n") {
		t.Errorf("stream does not end with [DONE]:\n%s", body)
	}
}

// Tokens must reach the client as they're produced, not all at the end.
func TestProxyStreamingIsNotBuffered(t *testing.T) {
	cfg := zeroCost()
	cfg.DecodePerToken = 100 * time.Millisecond
	gw := startGateway(t, router.NewRoundRobin(), startBackends(t, 1, cfg))

	start := time.Now()
	resp := postJSON(t, gw.URL+"/v1/completions", `{"prompt":"hi","max_tokens":10,"stream":true}`)
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "data: ") {
		t.Fatalf("first line %q, err %v", line, err)
	}
	// The full response takes ~900ms; the first token should arrive fast.
	if ttft := time.Since(start); ttft > 300*time.Millisecond {
		t.Errorf("first event after %v; stream is being buffered", ttft)
	}
}

func TestProxyBadRequestNotForwarded(t *testing.T) {
	backends := startBackends(t, 1, zeroCost())
	gw := startGateway(t, router.NewRoundRobin(), backends)
	resp := postJSON(t, gw.URL+"/v1/chat/completions", `{"messages":[]}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", resp.StatusCode)
	}
	if resp.Header.Get(BackendHeader) != "" {
		t.Error("bad request was forwarded to a backend")
	}
}

func TestProxyNoBackends(t *testing.T) {
	gw := startGateway(t, router.NewRoundRobin(), nil)
	if code := postJSON(t, gw.URL+"/v1/chat/completions", chatReq).StatusCode; code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", code)
	}
}

func TestProxyBackendDown(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close() // nothing listens on this URL any more
	gw := startGateway(t, router.NewRoundRobin(), []*router.Backend{{ID: "dead", URL: dead.URL}})
	if code := postJSON(t, gw.URL+"/v1/chat/completions", chatReq).StatusCode; code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502", code)
	}
}

// recordingRouter wraps round-robin and records Observer calls.
type recordingRouter struct {
	*router.RoundRobin
	mu       sync.Mutex
	started  int
	finished []error
}

func (r *recordingRouter) Started(*router.Backend, *router.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.started++
}

func (r *recordingRouter) Finished(_ *router.Backend, _ *router.Request, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finished = append(r.finished, err)
}

func TestProxyCallsObserver(t *testing.T) {
	rr := &recordingRouter{RoundRobin: router.NewRoundRobin()}
	gw := startGateway(t, rr, startBackends(t, 1, zeroCost()))
	io.ReadAll(postJSON(t, gw.URL+"/v1/chat/completions", chatReq).Body)

	// Finished runs after the response is written, so give it a moment.
	deadline := time.Now().Add(time.Second)
	for {
		rr.mu.Lock()
		done := len(rr.finished) == 1
		rr.mu.Unlock()
		if done || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	rr.mu.Lock()
	defer rr.mu.Unlock()
	if rr.started != 1 || len(rr.finished) != 1 || rr.finished[0] != nil {
		t.Fatalf("started %d, finished %v", rr.started, rr.finished)
	}
}

// A client hanging up mid-stream must cancel the backend request.
func TestProxyClientDisconnectCancelsUpstream(t *testing.T) {
	cfg := zeroCost()
	cfg.DecodePerToken = 50 * time.Millisecond
	cfg.MaxConcurrency = 1
	gw := startGateway(t, router.NewRoundRobin(), startBackends(t, 1, cfg))

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, gw.URL+"/v1/completions",
		strings.NewReader(`{"prompt":"x","max_tokens":200,"stream":true}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bufio.NewReader(resp.Body).ReadString('\n')
	cancel()
	resp.Body.Close()

	// The backend has one slot. If the upstream request kept running
	// (~10s) this would wait for it.
	start := time.Now()
	postJSON(t, gw.URL+"/v1/completions", `{"prompt":"y","max_tokens":1}`)
	if waited := time.Since(start); waited > time.Second {
		t.Fatalf("second request waited %v; upstream not cancelled", waited)
	}
}
