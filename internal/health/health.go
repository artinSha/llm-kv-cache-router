// Package health tracks which backends can take requests.
//
// A backend is taken out of use in two ways:
//
//   - Health checks. Every Interval, each backend's /health is fetched.
//     After FailAfter failures in a row the backend is marked down; after
//     RecoverAfter successes in a row it's marked up again.
//   - Circuit breaker. If BreakAfter real requests in a row fail (the
//     backend can't be reached, or answers with a 5xx error), the backend
//     is taken out for Cooldown at once, without waiting for health
//     checks. After the cooldown it gets requests again "on probation":
//     a single further failure takes it out again.
//
// Health checks notice a backend that is down even when no traffic goes to
// it. The breaker reacts within a few requests, between checks, and also
// catches a backend that answers /health but fails real requests.
package health

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/router"
)

// Config tunes a Tracker. Zero fields get the defaults shown.
type Config struct {
	Interval     time.Duration // time between health checks (1s)
	Timeout      time.Duration // how long a check may take (500ms)
	FailAfter    int           // failed checks in a row before down (2)
	RecoverAfter int           // passed checks in a row before up again (2)
	BreakAfter   int           // failed requests in a row before the breaker opens (3)
	Cooldown     time.Duration // how long an opened breaker keeps a backend out (5s)

	// OnDown is called (outside the tracker's lock) when health checks mark
	// a backend down, or it's removed from the pool. Either way its cache
	// is probably gone; the gateway uses this to forget the backend's
	// cache contents.
	OnDown func(id string)
	// OnRemove is called (outside the lock) when a backend leaves the pool.
	OnRemove func(id string)
	Client   *http.Client // for health checks (default: a plain client)
	Logger   *slog.Logger
}

func (c *Config) setDefaults() {
	orDefault(&c.Interval, time.Second)
	orDefault(&c.Timeout, 500*time.Millisecond)
	orDefault(&c.Cooldown, 5*time.Second)
	orDefault(&c.FailAfter, 2)
	orDefault(&c.RecoverAfter, 2)
	orDefault(&c.BreakAfter, 3)
	if c.OnDown == nil {
		c.OnDown = func(string) {}
	}
	if c.OnRemove == nil {
		c.OnRemove = func(string) {}
	}
	if c.Client == nil {
		c.Client = &http.Client{}
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
}

// orDefault sets *v to def if it's zero or negative.
func orDefault[T int | time.Duration](v *T, def T) {
	if *v <= 0 {
		*v = def
	}
}

// Tracker keeps the up/down state of each backend. Safe for concurrent use.
type Tracker struct {
	cfg      Config
	backends []*router.Backend
	now      func() time.Time

	mu    sync.Mutex
	state map[string]*backendState
}

type backendState struct {
	down       bool      // marked down by health checks
	checkFails int       // failed health checks in a row
	checkOKs   int       // passed health checks in a row
	reqFails   int       // failed requests in a row
	openUntil  time.Time // breaker open (backend out) until then
}

// usable reports whether the backend may take requests at time now.
func (s *backendState) usable(now time.Time) bool {
	return !s.down && !now.Before(s.openUntil)
}

// New returns a tracker for backends. All start as up, so the gateway can
// serve at once; the first checks correct this within FailAfter intervals.
func New(backends []*router.Backend, cfg Config) *Tracker {
	cfg.setDefaults()
	t := &Tracker{
		cfg:      cfg,
		backends: backends,
		now:      time.Now,
		state:    make(map[string]*backendState),
	}
	for _, b := range backends {
		t.state[b.ID] = &backendState{}
	}
	return t
}

// SetBackends replaces the pool, for when backends come and go (say,
// found through DNS). New backends start as up; backends no longer listed
// are forgotten. Order should be stable, e.g. sorted by ID.
func (t *Tracker) SetBackends(backends []*router.Backend) {
	t.mu.Lock()
	keep := make(map[string]bool, len(backends))
	for _, b := range backends {
		keep[b.ID] = true
		if _, ok := t.state[b.ID]; !ok {
			t.state[b.ID] = &backendState{}
			t.cfg.Logger.Info("backend added", "backend", b.ID)
		}
	}
	var removed []string
	for id := range t.state {
		if !keep[id] {
			delete(t.state, id)
			removed = append(removed, id)
			t.cfg.Logger.Info("backend removed", "backend", id)
		}
	}
	t.backends = backends
	t.mu.Unlock()

	for _, id := range removed {
		t.cfg.OnDown(id)
		t.cfg.OnRemove(id)
	}
}

// States returns whether each backend in the pool is usable now.
func (t *Tracker) States() map[string]bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	out := make(map[string]bool, len(t.state))
	for id, s := range t.state {
		out[id] = s.usable(now)
	}
	return out
}

// Len returns how many backends are in the pool, usable or not.
func (t *Tracker) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.backends)
}

// Available returns the backends that may take a request now, in their
// configured order: not marked down and without an open breaker.
func (t *Tracker) Available() []*router.Backend {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	out := make([]*router.Backend, 0, len(t.backends))
	for _, b := range t.backends {
		if t.state[b.ID].usable(now) {
			out = append(out, b)
		}
	}
	return out
}

// Report records the outcome of a real request to backend id. failed
// should be true only for the backend's faults (unreachable, 5xx, reply
// cut off), not for bad requests or clients that disconnect.
func (t *Tracker) Report(id string, failed bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.state[id]
	if !ok {
		return
	}
	if !failed {
		s.reqFails = 0
		return
	}
	s.reqFails++
	now := t.now()
	if s.reqFails >= t.cfg.BreakAfter && !now.Before(s.openUntil) {
		s.openUntil = now.Add(t.cfg.Cooldown)
		// On probation after the cooldown: one more failure reopens it.
		s.reqFails = t.cfg.BreakAfter - 1
		t.cfg.Logger.Warn("circuit breaker opened", "backend", id, "cooldown", t.cfg.Cooldown)
	}
}

// Run checks every backend each Interval until ctx ends.
func (t *Tracker) Run(ctx context.Context) {
	tick := time.NewTicker(t.cfg.Interval)
	defer tick.Stop()
	for {
		t.CheckAll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// CheckAll checks every backend once, in parallel, and records the results.
func (t *Tracker) CheckAll(ctx context.Context) {
	t.mu.Lock()
	backends := t.backends
	t.mu.Unlock()
	var wg sync.WaitGroup
	for _, b := range backends {
		wg.Go(func() {
			ok := t.check(ctx, b)
			if ctx.Err() == nil {
				t.recordCheck(b.ID, ok)
			}
		})
	}
	wg.Wait()
}

// check fetches b's /health and reports whether it answered 200 in time.
func (t *Tracker) check(ctx context.Context, b *router.Backend) bool {
	ctx, cancel := context.WithTimeout(ctx, t.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.URL+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := t.cfg.Client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (t *Tracker) recordCheck(id string, ok bool) {
	t.mu.Lock()
	s, found := t.state[id]
	if !found { // removed while being checked
		t.mu.Unlock()
		return
	}
	wentDown := false
	if ok {
		s.checkFails = 0
		s.checkOKs++
		if s.down && s.checkOKs >= t.cfg.RecoverAfter {
			s.down = false
			s.reqFails = 0
			s.openUntil = time.Time{}
			t.cfg.Logger.Info("backend up", "backend", id)
		}
	} else {
		s.checkOKs = 0
		s.checkFails++
		if !s.down && s.checkFails >= t.cfg.FailAfter {
			s.down = true
			wentDown = true
			t.cfg.Logger.Warn("backend down", "backend", id)
		}
	}
	t.mu.Unlock()
	if wentDown {
		t.cfg.OnDown(id)
	}
}
