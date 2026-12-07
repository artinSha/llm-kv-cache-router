package health

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/router"
)

func ids(bs []*router.Backend) []string {
	out := make([]string, len(bs))
	for i, b := range bs {
		out[i] = b.ID
	}
	return out
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// healthServer answers /health with 200 while healthy is true, else 503.
func healthServer(t *testing.T, healthy *atomic.Bool) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !healthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestChecksMarkDownAndUp(t *testing.T) {
	var aOK, bOK atomic.Bool
	aOK.Store(true)
	bOK.Store(true)
	a, b := healthServer(t, &aOK), healthServer(t, &bOK)
	var downs []string
	tr := New([]*router.Backend{{ID: "a", URL: a.URL}, {ID: "b", URL: b.URL}},
		Config{FailAfter: 2, RecoverAfter: 2, Logger: quiet, OnDown: func(id string) { downs = append(downs, id) }})
	ctx := context.Background()

	bOK.Store(false)
	tr.CheckAll(ctx)
	if got := ids(tr.Available()); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("after 1 failed check: %v, want b still up", got)
	}
	tr.CheckAll(ctx)
	if got := ids(tr.Available()); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("after 2 failed checks: %v, want only a", got)
	}
	if !slices.Equal(downs, []string{"b"}) {
		t.Fatalf("OnDown calls: %v, want [b]", downs)
	}

	bOK.Store(true)
	tr.CheckAll(ctx)
	if len(tr.Available()) != 1 {
		t.Fatal("b back after 1 passed check, want 2")
	}
	tr.CheckAll(ctx)
	if got := ids(tr.Available()); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("after 2 passed checks: %v, want a and b", got)
	}
}

func TestUnreachableBackendGoesDown(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // nothing listens there now
	tr := New([]*router.Backend{{ID: "a", URL: url}}, Config{FailAfter: 1, Logger: quiet})
	tr.CheckAll(context.Background())
	if len(tr.Available()) != 0 {
		t.Fatal("unreachable backend still available")
	}
}

func TestBreakerOpensAndRecovers(t *testing.T) {
	now := time.Unix(1000, 0)
	tr := New([]*router.Backend{{ID: "a"}, {ID: "b"}},
		Config{BreakAfter: 3, Cooldown: 5 * time.Second, Logger: quiet})
	tr.now = func() time.Time { return now }

	tr.Report("a", true)
	tr.Report("a", true)
	tr.Report("a", false) // a success resets the count
	tr.Report("a", true)
	tr.Report("a", true)
	if len(tr.Available()) != 2 {
		t.Fatal("breaker opened before 3 failures in a row")
	}
	tr.Report("a", true)
	if got := ids(tr.Available()); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("after 3 failures in a row: %v, want only b", got)
	}

	now = now.Add(5 * time.Second)
	if len(tr.Available()) != 2 {
		t.Fatal("a not back after the cooldown")
	}
	// On probation: one more failure reopens the breaker.
	tr.Report("a", true)
	if len(tr.Available()) != 1 {
		t.Fatal("failure on probation didn't reopen the breaker")
	}
	now = now.Add(5 * time.Second)
	tr.Report("a", false) // success ends probation
	tr.Report("a", true)
	if len(tr.Available()) != 2 {
		t.Fatal("one failure after a success reopened the breaker")
	}
}

func TestSetBackendsAddsAndRemoves(t *testing.T) {
	var downs, removed []string
	tr := New([]*router.Backend{{ID: "a"}, {ID: "b"}}, Config{Logger: quiet,
		OnDown:   func(id string) { downs = append(downs, id) },
		OnRemove: func(id string) { removed = append(removed, id) }})
	tr.Report("b", true) // some state that must not leak into a new "b"

	tr.SetBackends([]*router.Backend{{ID: "a"}, {ID: "c"}})
	if got := ids(tr.Available()); !slices.Equal(got, []string{"a", "c"}) {
		t.Fatalf("available %v, want [a c]", got)
	}
	if !slices.Equal(downs, []string{"b"}) || !slices.Equal(removed, []string{"b"}) {
		t.Fatalf("OnDown %v OnRemove %v, want [b] for both", downs, removed)
	}
	if st := tr.States(); len(st) != 2 || !st["a"] || !st["c"] {
		t.Fatalf("States %v", st)
	}
	if tr.Len() != 2 {
		t.Fatalf("Len %d, want 2", tr.Len())
	}
}
