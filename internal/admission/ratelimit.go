package admission

import (
	"sync"
	"time"
)

// RateLimiter gives each tenant (a customer, identified by API key) its
// own allowance of requests, so one busy tenant can't use up the whole
// gateway.
//
// It's a "token bucket": each tenant has a bucket holding up to Burst
// tokens, refilled at Rate tokens per second. Each request takes a token;
// with the bucket empty, the request is refused. So a tenant can send
// Burst requests at once, and Rate per second over time.
//
// Safe for concurrent use.
type RateLimiter struct {
	rate  float64 // tokens added per second
	burst float64 // bucket size
	now   func() time.Time

	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time // when tokens was last brought up to date
}

// NewRateLimiter returns a limiter allowing rate requests per second per
// tenant, with bursts of up to burst (at least 1).
func NewRateLimiter(rate float64, burst int) *RateLimiter {
	return &RateLimiter{
		rate:    rate,
		burst:   float64(max(burst, 1)),
		now:     time.Now,
		buckets: make(map[string]*bucket),
	}
}

// Allow takes a token from tenant's bucket. If the bucket is empty it
// returns false and how long until a token will be there.
func (l *RateLimiter) Allow(tenant string) (ok bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, found := l.buckets[tenant]
	if !found {
		b = &bucket{tokens: l.burst, last: now} // new tenants start full
		l.buckets[tenant] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now

	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	return false, time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
}
