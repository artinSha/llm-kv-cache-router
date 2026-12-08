package router

import (
	"errors"
	"sync"
	"testing"
)

// Compile-time check: least-loaded needs the Observer hooks to see load.
var _ Observer = (*LeastLoaded)(nil)

func TestLeastLoadedPicksLowestLoad(t *testing.T) {
	l := NewLeastLoaded(InFlightRequests)
	bs := backends("a", "b", "c")
	req := &Request{}

	l.Started(bs[0], req)
	l.Started(bs[0], req)
	l.Started(bs[2], req)
	// a=2, b=0, c=1
	for range 5 {
		if b, _ := l.Pick(req, bs); b.ID != "b" {
			t.Fatalf("picked %s, want b", b.ID)
		}
	}
	l.Finished(bs[0], req, nil)
	l.Finished(bs[0], req, errors.New("failed requests also release load"))
	// a=0, b=0, c=1: never c.
	for range 6 {
		if b, _ := l.Pick(req, bs); b.ID == "c" {
			t.Fatal("picked the loaded backend while others were idle")
		}
	}
}

// When every backend is equally loaded, work should rotate, not pile on
// the first backend.
func TestLeastLoadedRotatesTies(t *testing.T) {
	l := NewLeastLoaded(InFlightRequests)
	bs := backends("a", "b", "c")
	got := ""
	for range 6 {
		b, _ := l.Pick(&Request{}, bs)
		got += b.ID
	}
	if got != "abcabc" {
		t.Fatalf("idle picks %q, want abcabc", got)
	}
}

func TestLeastLoadedTokenMetric(t *testing.T) {
	l := NewLeastLoaded(InFlightTokens)
	bs := backends("a", "b")
	// One big request on a, three small ones on b.
	l.Started(bs[0], &Request{PromptTokens: 10000})
	for range 3 {
		l.Started(bs[1], &Request{PromptTokens: 100})
	}
	if b, _ := l.Pick(&Request{}, bs); b.ID != "b" {
		t.Fatalf("token metric picked %s, want b", b.ID)
	}
	// The request metric would see a=1, b=3 and pick a.
	lr := NewLeastLoaded(InFlightRequests)
	lr.Started(bs[0], &Request{})
	for range 3 {
		lr.Started(bs[1], &Request{})
	}
	if b, _ := lr.Pick(&Request{}, bs); b.ID != "a" {
		t.Fatalf("request metric picked %s, want a", b.ID)
	}
	if l.Name() != "leastload-tokens" || lr.Name() != "leastload-requests" {
		t.Errorf("names %q, %q", l.Name(), lr.Name())
	}
}

func TestLeastLoadedReleasesAllLoad(t *testing.T) {
	l := NewLeastLoaded(InFlightTokens)
	b := backends("a")[0]
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			req := &Request{PromptTokens: i}
			l.Started(b, req)
			l.Finished(b, req, nil)
		})
	}
	wg.Wait()
	if got := l.Load("a"); got != 0 {
		t.Fatalf("load %d after all requests finished, want 0", got)
	}
}

func TestLeastLoadedNoBackends(t *testing.T) {
	if _, err := NewLeastLoaded(InFlightRequests).Pick(&Request{}, nil); !errors.Is(err, ErrNoBackends) {
		t.Fatalf("err = %v", err)
	}
}
