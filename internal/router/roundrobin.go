package router

import "sync/atomic"

// RoundRobin sends request n to candidates[n % len(candidates)]. It ignores
// the prompt entirely, which makes it the baseline: requests from one agent
// session spread across every backend, so each backend recomputes the
// shared prefix and the KV cache helps little.
type RoundRobin struct {
	next atomic.Uint64
}

// NewRoundRobin returns a round-robin policy starting at the first candidate.
func NewRoundRobin() *RoundRobin {
	return &RoundRobin{}
}

func (r *RoundRobin) Name() string { return "roundrobin" }

// Pick returns the next backend in rotation. An atomic counter keeps it
// lock-free and safe for concurrent use. If the candidate list changes size
// (a backend fails or joins) the rotation shifts, which is fine: round-robin
// only promises an even spread over time.
func (r *RoundRobin) Pick(_ *Request, candidates []*Backend) (*Backend, error) {
	if len(candidates) == 0 {
		return nil, ErrNoBackends
	}
	n := r.next.Add(1) - 1
	return candidates[n%uint64(len(candidates))], nil
}
