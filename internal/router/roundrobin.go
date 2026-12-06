package router

import "sync/atomic"

// RoundRobin takes backends in turn: a, b, c, a, b, c, ...
//
// It's the baseline the other policies are compared against. It ignores
// the prompt, so the turns of one conversation land on different backends
// and each backend has to process the shared history again.
type RoundRobin struct {
	next atomic.Uint64
}

// NewRoundRobin returns a round-robin policy.
func NewRoundRobin() *RoundRobin {
	return &RoundRobin{}
}

func (r *RoundRobin) Name() string { return "roundrobin" }

// Pick returns the next backend in turn.
func (r *RoundRobin) Pick(_ *Request, candidates []*Backend) (*Backend, error) {
	if len(candidates) == 0 {
		return nil, ErrNoBackends
	}
	n := r.next.Add(1) - 1
	return candidates[n%uint64(len(candidates))], nil
}
