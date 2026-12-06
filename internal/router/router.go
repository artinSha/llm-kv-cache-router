// Package router defines how the gateway picks a backend for each request,
// and holds the routing policies (round-robin now; least-loaded and
// prefix-aware in later milestones).
//
// Design notes:
//
//   - The router is given only the candidate backends that may receive
//     traffic. Health checking, circuit breaking and draining happen
//     before routing and remove backends from the candidate list. Keeping
//     them apart means each policy only answers "which of these?", and
//     every policy gets failure handling for free.
//
//   - Policies must be deterministic: the same sequence of requests and
//     candidate lists must produce the same choices. Benchmarks compare
//     policies, and a random policy would make runs hard to reproduce. If a
//     policy needs randomness it takes an explicit seed.
//
//   - Callers should pass candidates in a stable order (e.g. sorted by ID),
//     because index-based policies like round-robin depend on that order.
package router

import "errors"

// Backend is one inference server in the pool.
type Backend struct {
	// ID is a stable name, used in metrics, logs and the prefix index.
	ID string
	// URL is the base URL requests are sent to, e.g. "http://10.0.0.5:8000".
	URL string
}

// Request is what a policy knows about an incoming request. It holds only
// what routing decisions need, not the full request body.
type Request struct {
	// PromptTokens is the approximate prompt length in tokens.
	PromptTokens int
	// BlockHashes are the chained prefix hashes of the prompt
	// (see package prefix). Used by prefix-aware routing.
	BlockHashes []uint64
}

// Router picks one backend for a request.
type Router interface {
	// Name identifies the policy in metrics and benchmark results.
	Name() string
	// Pick chooses a backend from candidates. It returns ErrNoBackends
	// when candidates is empty. It must be safe for concurrent use.
	Pick(req *Request, candidates []*Backend) (*Backend, error)
}

// Observer is implemented by policies that need to know what happens after
// routing. Least-loaded routing counts in-flight requests; prefix-aware
// routing records which backend now holds which prefix. The gateway calls
// these hooks for any policy that implements them.
type Observer interface {
	// Started is called just before the request is sent to b, so load
	// counts include requests still waiting for a response.
	Started(b *Backend, req *Request)
	// Finished is called when the request to b ends. err is nil on success.
	Finished(b *Backend, req *Request, err error)
}

// ErrNoBackends means there was no backend to route to.
var ErrNoBackends = errors.New("router: no candidate backends")
