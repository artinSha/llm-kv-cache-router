package router

import "sync"

// LoadMetric is what LeastLoaded counts as a backend's load.
type LoadMetric int

const (
	// InFlightRequests counts requests sent to the backend and not yet
	// finished.
	InFlightRequests LoadMetric = iota
	// InFlightTokens adds up the prompt lengths of those requests, since
	// a long prompt is much more work than a short one.
	InFlightTokens
)

func (m LoadMetric) String() string {
	if m == InFlightTokens {
		return "tokens"
	}
	return "requests"
}

// LeastLoaded sends each request to the backend with the least work in
// progress. Like round-robin it ignores the prompt, so it balances load
// but doesn't keep a conversation on the backend that has its history.
//
// It only counts requests sent by this gateway. If several gateways share
// the backends, each sees only part of the load.
type LeastLoaded struct {
	metric LoadMetric

	mu   sync.Mutex
	load map[string]int // backend ID -> current load
	// next moves the starting point for breaking ties, so equally loaded
	// backends take turns. Otherwise an idle system would send everything
	// to the first backend.
	next uint64
}

// NewLeastLoaded returns a least-loaded policy using the given metric.
func NewLeastLoaded(metric LoadMetric) *LeastLoaded {
	return &LeastLoaded{metric: metric, load: make(map[string]int)}
}

func (l *LeastLoaded) Name() string { return "leastload-" + l.metric.String() }

// Pick returns the candidate with the lowest load.
func (l *LeastLoaded) Pick(_ *Request, candidates []*Backend) (*Backend, error) {
	if len(candidates) == 0 {
		return nil, ErrNoBackends
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	n := len(candidates)
	start := int(l.next % uint64(n))
	l.next++

	best := candidates[start]
	bestLoad := l.load[best.ID]
	for k := 1; k < n; k++ {
		b := candidates[(start+k)%n]
		if load := l.load[b.ID]; load < bestLoad {
			best, bestLoad = b, load
		}
	}
	return best, nil
}

// Started adds the request's load to b.
func (l *LeastLoaded) Started(b *Backend, req *Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.load[b.ID] += l.cost(req)
}

// Finished removes the request's load from b, whether it succeeded or not.
func (l *LeastLoaded) Finished(b *Backend, req *Request, _ error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.load[b.ID] -= l.cost(req)
	if l.load[b.ID] <= 0 {
		delete(l.load, b.ID)
	}
}

// Load returns backend id's current load.
func (l *LeastLoaded) Load(id string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.load[id]
}

func (l *LeastLoaded) cost(req *Request) int {
	if l.metric == InFlightTokens {
		return max(req.PromptTokens, 1) // an empty prompt still counts a little
	}
	return 1
}
