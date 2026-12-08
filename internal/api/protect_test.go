package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/admission"
	"github.com/artinSha/llm-kv-cache-router/internal/fakebackend"
	"github.com/artinSha/llm-kv-cache-router/internal/router"
)

func startGatewayWith(t *testing.T, cfg Config) *httptest.Server {
	t.Helper()
	if cfg.Router == nil {
		cfg.Router = router.NewRoundRobin()
	}
	srv := httptest.NewServer(New(cfg).Handler())
	t.Cleanup(srv.Close)
	return srv
}

func postWithKey(t *testing.T, url, key string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", url+"/v1/chat/completions", strings.NewReader(chatReq))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestAPIKeysRequiredAndNotForwarded(t *testing.T) {
	var gotAuth []string
	var mu sync.Mutex
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(backend.Close)
	tenants, _ := admission.ParseTenants("secret=acme")
	gw := startGatewayWith(t, Config{Backends: []*router.Backend{{ID: "a", URL: backend.URL}}, Tenants: tenants})

	if code := postWithKey(t, gw.URL, "").StatusCode; code != http.StatusUnauthorized {
		t.Errorf("no key: status %d, want 401", code)
	}
	if code := postWithKey(t, gw.URL, "wrong").StatusCode; code != http.StatusUnauthorized {
		t.Errorf("wrong key: status %d, want 401", code)
	}
	if code := postWithKey(t, gw.URL, "secret").StatusCode; code != http.StatusOK {
		t.Errorf("good key: status %d, want 200", code)
	}
	if len(gotAuth) != 1 || gotAuth[0] != "" {
		t.Errorf("backend saw Authorization %q, want one request with none", gotAuth)
	}
}

func TestRateLimitAnswers429WithRetryAfter(t *testing.T) {
	backends := startBackends(t, 1, zeroCost())
	gw := startGatewayWith(t, Config{Backends: backends, Limiter: admission.NewRateLimiter(0.5, 2)})

	for i := range 2 {
		if code := postWithKey(t, gw.URL, "").StatusCode; code != http.StatusOK {
			t.Fatalf("request %d: status %d, want 200", i+1, code)
		}
	}
	resp := postWithKey(t, gw.URL, "")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status %d, want 429", resp.StatusCode)
	}
	if ra := resp.Header.Get("Retry-After"); ra != "2" { // one token at 0.5/s
		t.Errorf("Retry-After %q, want 2", ra)
	}
}

func TestQueueFullAnswers429(t *testing.T) {
	cfg := zeroCost()
	cfg.DecodePerToken = 100 * time.Millisecond // each request takes ~0.4s
	backends := startBackends(t, 1, cfg)
	q := admission.NewQueue(1, 1)
	gw := startGatewayWith(t, Config{Backends: backends, Queue: q})

	codes := make(chan int, 2)
	for range 2 { // one runs, one waits
		go func() {
			resp, err := http.Post(gw.URL+"/v1/chat/completions", "application/json", strings.NewReader(chatReq))
			if err != nil {
				codes <- 0
				return
			}
			resp.Body.Close()
			codes <- resp.StatusCode
		}()
	}
	deadline := time.Now().Add(time.Second)
	for q.Waiting() < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	resp := postWithKey(t, gw.URL, "") // line full
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("status %d Retry-After %q, want 429 with Retry-After", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	for range 2 {
		if code := <-codes; code != http.StatusOK {
			t.Errorf("queued request: status %d, want 200", code)
		}
	}
}

// fakeHealth lists fixed backends and records reports.
type fakeHealth struct {
	mu        sync.Mutex
	available []*router.Backend
	reports   map[string][]bool
}

func (h *fakeHealth) Available() []*router.Backend { return h.available }
func (h *fakeHealth) Report(id string, failed bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.reports == nil {
		h.reports = map[string][]bool{}
	}
	h.reports[id] = append(h.reports[id], failed)
}

// reportsFor waits until n outcomes are recorded for id (the gateway
// records them just after the reply, so a test can see the reply first).
func (h *fakeHealth) reportsFor(t *testing.T, id string, n int) []bool {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		h.mu.Lock()
		r := append([]bool(nil), h.reports[id]...)
		h.mu.Unlock()
		if len(r) >= n || time.Now().After(deadline) {
			return r
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRetriesAnotherBackendWhenUnreachable(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	live := startBackends(t, 1, zeroCost())[0]
	h := &fakeHealth{available: []*router.Backend{{ID: "dead", URL: dead.URL}, live}}
	gw := startGatewayWith(t, Config{Backends: h.available, Health: h, MaxAttempts: 2})

	// Round-robin picks "dead" first; the retry must reach "a".
	resp := postWithKey(t, gw.URL, "")
	if resp.StatusCode != http.StatusOK || resp.Header.Get(BackendHeader) != "a" {
		t.Fatalf("status %d from %q, want 200 from a", resp.StatusCode, resp.Header.Get(BackendHeader))
	}
	if r := h.reportsFor(t, "dead", 1); len(r) != 1 || !r[0] {
		t.Errorf("dead reports %v, want one failure", r)
	}
	if r := h.reportsFor(t, "a", 1); len(r) != 1 || r[0] {
		t.Errorf("a reports %v, want one success", r)
	}
}

func TestNoBackendsAvailableAnswers503(t *testing.T) {
	h := &fakeHealth{}
	backends := startBackends(t, 1, zeroCost())
	gw := startGatewayWith(t, Config{Backends: backends, Health: h})
	resp := postWithKey(t, gw.URL, "")
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("status %d, want 503 with Retry-After", resp.StatusCode)
	}
}

func TestServerErrorsAreReportedAsFailures(t *testing.T) {
	cfg := zeroCost()
	srv := fakebackend.New(cfg)
	backend := httptest.NewServer(srv.Handler())
	t.Cleanup(backend.Close)
	put, _ := http.NewRequest("PUT", backend.URL+"/admin/faults", strings.NewReader(`{"error_rate":1}`))
	if resp, err := http.DefaultClient.Do(put); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
	}
	h := &fakeHealth{available: []*router.Backend{{ID: "a", URL: backend.URL}}}
	gw := startGatewayWith(t, Config{Backends: h.available, Health: h, MaxAttempts: 2})

	if code := postWithKey(t, gw.URL, "").StatusCode; code != http.StatusInternalServerError {
		t.Fatalf("status %d, want the backend's 500 passed through", code)
	}
	if r := h.reportsFor(t, "a", 1); len(r) != 1 || !r[0] {
		t.Errorf("reports %v, want one failure and no retry (the backend replied)", r)
	}
}

func TestClientLeavingWhileQueuedFreesItsPlace(t *testing.T) {
	q := admission.NewQueue(1, 5)
	if err := q.Acquire(context.Background()); err != nil { // occupy the only slot
		t.Fatal(err)
	}
	backends := startBackends(t, 1, zeroCost())
	gw := startGatewayWith(t, Config{Backends: backends, Queue: q})

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", gw.URL+"/v1/chat/completions", strings.NewReader(chatReq))
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
		t.Fatal("request finished while the only slot was taken")
	}
	deadline := time.Now().Add(time.Second)
	for q.Waiting() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if q.Waiting() != 0 {
		t.Fatal("client that left is still in line")
	}
}
