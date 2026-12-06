package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
	"github.com/artinSha/llm-kv-cache-router/internal/router"
)

// crashingBackend writes the given body parts with flushes in between, then
// drops the connection without finishing the response, like a backend
// process that dies mid-request.
func crashingBackend(t *testing.T, contentType string, parts ...string) *router.Backend {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(http.StatusOK)
		for _, p := range parts {
			w.Write([]byte(p))
			w.(http.Flusher).Flush()
		}
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(srv.Close)
	return &router.Backend{ID: "crashy", URL: srv.URL}
}

func TestSSEBackendCrashEndsWithErrorEvent(t *testing.T) {
	backend := crashingBackend(t, "text/event-stream",
		"data: {\"n\":1}\n\n",
		"data: {\"n\":2}\n\n",
		"data: {\"n\":3, \"trunc", // partial event, then the crash
	)
	gw := startGateway(t, router.NewRoundRobin(), []*router.Backend{backend})

	resp := postJSON(t, gw.URL+"/v1/completions", `{"prompt":"x"}`)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("client saw a broken connection instead of a clean end: %v", err)
	}

	events := strings.Split(strings.TrimSuffix(string(body), "\n\n"), "\n\n")
	if len(events) != 3 {
		t.Fatalf("got %d events, want 2 complete + 1 error:\n%s", len(events), body)
	}
	if events[0] != `data: {"n":1}` || events[1] != `data: {"n":2}` {
		t.Errorf("complete events altered: %q", events[:2])
	}
	if strings.Contains(string(body), "trunc") {
		t.Error("partial event was forwarded")
	}
	var e openai.ErrorResponse
	if err := json.Unmarshal([]byte(strings.TrimPrefix(events[2], "data: ")), &e); err != nil || e.Error.Type != "upstream_error" {
		t.Errorf("last event is not an error event: %q (%v)", events[2], err)
	}
}

// A crash exactly at an event boundary is still a crash: the transport
// reports the unfinished chunked body as unexpected EOF.
func TestSSEBackendCrashAtEventBoundary(t *testing.T) {
	backend := crashingBackend(t, "text/event-stream", "data: {\"n\":1}\n\n")
	gw := startGateway(t, router.NewRoundRobin(), []*router.Backend{backend})

	body, _ := io.ReadAll(postJSON(t, gw.URL+"/v1/completions", `{"prompt":"x"}`).Body)
	if !strings.Contains(string(body), "upstream_error") {
		t.Fatalf("no error event after crash:\n%s", body)
	}
}

func TestNonStreamingBackendCrashFailsClientRequest(t *testing.T) {
	backend := crashingBackend(t, "application/json", `{"id":"x","choi`)
	gw := startGateway(t, router.NewRoundRobin(), []*router.Backend{backend})

	resp := postJSON(t, gw.URL+"/v1/completions", `{"prompt":"x"}`)
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Fatal("truncated JSON body was delivered as if complete")
	}
}

func TestIsBlankLine(t *testing.T) {
	for line, want := range map[string]bool{"\n": true, "\r\n": true, "data: x\n": false, "x\n": false} {
		if got := isBlankLine([]byte(line)); got != want {
			t.Errorf("isBlankLine(%q) = %v", line, got)
		}
	}
}
