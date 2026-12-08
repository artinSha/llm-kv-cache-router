package admission

import (
	"testing"
	"time"
)

// fakeClock is a clock the test moves by hand.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newTestLimiter(rate float64, burst int) (*RateLimiter, *fakeClock) {
	clock := &fakeClock{t: time.Unix(1000, 0)}
	l := NewRateLimiter(rate, burst)
	l.now = clock.now
	return l, clock
}

func TestRateLimiterBurstThenRefuse(t *testing.T) {
	l, _ := newTestLimiter(10, 3)
	for i := range 3 {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("request %d of the burst refused", i+1)
		}
	}
	ok, retry := l.Allow("a")
	if ok {
		t.Fatal("request past the burst allowed")
	}
	if retry != 100*time.Millisecond { // one token at 10/s
		t.Errorf("retryAfter = %v, want 100ms", retry)
	}
}

func TestRateLimiterRefills(t *testing.T) {
	l, clock := newTestLimiter(10, 1)
	l.Allow("a")
	if ok, _ := l.Allow("a"); ok {
		t.Fatal("allowed with an empty bucket")
	}
	clock.advance(100 * time.Millisecond)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("refused after a token was added")
	}
	// A long pause refills only up to the burst.
	clock.advance(time.Hour)
	l.Allow("a")
	if ok, _ := l.Allow("a"); ok {
		t.Fatal("bucket held more than burst")
	}
}

func TestRateLimiterTenantsAreSeparate(t *testing.T) {
	l, _ := newTestLimiter(1, 1)
	l.Allow("a")
	if ok, _ := l.Allow("a"); ok {
		t.Fatal("a allowed past its limit")
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("b refused because of a's traffic")
	}
}
