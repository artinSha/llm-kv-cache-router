package router

import "sync"

// LoadMetric is what least-loaded routing counts as load.
type LoadMetric int

const (
	// InFlightRequests counts requests sent to a backend that haven't
	// finished.
	InFlightRequests LoadMetric = iota
	// InFlightTokens sums the prompt tokens of those requests. A
	// 20k-token agent turn costs far more prefill than a 200-token chat,
	// and request counts treat them the same.
	InFlightTokens
)

func (m LoadMetric) String() string {
	if m == InFlightTokens {
		return "tokens"
	}
	return "requests"
}

// LeastLoaded sends each request to the candidate with the least load
// currently in flight from this gateway.
//
// It balances load but ignores the prompt, so like round-robin it spreads
// one session's turns across backends and loses cache affinity. It is the
// "pure load balance" end of the trade-off prefix-aware routing tunes.
//
// Load is what this gateway has sent and not yet seen finish (via the
// Observer hooks). With several gateway replicas, each sees only its own
// share. That's a known limitation of gateway-side load tracking; reading
// queue depth from the backends would fix it at the cost of staleness.
type LeastLoaded struct {
	metric LoadMetric

	mu   sync.Mutex
	load map[string]int // backend ID -> in-flight load
	// next rotates where tie-breaking starts, so equally loaded backends
	// share work instead of the first one always winning. When the system
	// is idle every backend ties, and always picking the first would
	// accidentally create cache affinity and muddy comparisons.
	next uint64
}

// NewLeastLoaded returns a least-loaded policy using the given metric.
func NewLeastLoaded(metric LoadMetric) *LeastLoaded {
	return &LeastLoaded{metric: metric, load: make(map[string]int)}
}

func (l *LeastLoaded) Name() string { return "leastload-" + l.metric.String() }

// Pick returns the candidate with the lowest load. Ties go to the first
// tied candidate at or after a rotating start position, which keeps the
// choice deterministic for a given sequence of calls.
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
		delete(l.load, b.ID) // keep the map from growing with old backends
	}
}

// Load returns b's current in-flight load, for tests and metrics.
func (l *LeastLoaded) Load(id string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.load[id]
}

func (l *LeastLoaded) cost(req *Request) int {
	if l.metric == InFlightTokens {
		// At least 1, so even an empty prompt counts as some load.
		return max(req.PromptTokens, 1)
	}
	return 1
}
