// Package router decides which backend handles each request. Each way of
// deciding (a "policy") implements the Router interface.
//
// Rules every policy follows:
//   - It only chooses among the backends it's given. Unhealthy backends are
//     removed from that list beforehand, so policies don't deal with failures.
//   - Given the same requests in the same order, it makes the same choices.
//     Benchmarks rely on this to be repeatable.
//   - Backends are passed in the same order every time.
package router

import "errors"

// Backend is one inference server.
type Backend struct {
	ID  string // short stable name, used in logs and results
	URL string // base URL, e.g. "http://10.0.0.5:8000"
}

// Request is what a policy knows about an incoming request.
type Request struct {
	PromptTokens int      // approximate prompt length
	BlockHashes  []uint64 // identifies the prompt's start (see package prefix)
}

// Router picks a backend for each request.
type Router interface {
	Name() string
	// Pick chooses one of candidates, or returns ErrNoBackends if there
	// are none. Safe to call from many goroutines at once.
	Pick(req *Request, candidates []*Backend) (*Backend, error)
}

// Observer is implemented by policies that need to know when requests
// start and finish, for example to count each backend's current load.
// The gateway calls these for any policy that has them.
type Observer interface {
	// Started is called just before the request is sent to b.
	Started(b *Backend, req *Request)
	// Finished is called when the request ends; err is nil on success.
	Finished(b *Backend, req *Request, err error)
}

// ErrNoBackends means there was no backend to choose from.
var ErrNoBackends = errors.New("router: no candidate backends")
