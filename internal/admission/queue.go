// Package admission decides whether the gateway accepts a request, and
// when. It keeps the gateway from taking on more work than the backends can
// handle: past a limit, clients are told to come back later (HTTP 429)
// instead of waiting without end.
package admission

import (
	"container/list"
	"context"
	"errors"
	"sync"
)

// ErrQueueFull means the waiting line is full and the request is refused.
var ErrQueueFull = errors.New("admission: queue full")

// Queue limits how many requests the gateway has at the backends at once.
// Requests beyond that wait in line, first come first served. When the
// line is full too, new requests are refused at once.
//
// Why wait here rather than at the backends? A request waiting in the
// gateway hasn't been given a backend yet, so when a slot frees up the
// router chooses using the load at that moment. And a bounded line bounds
// the wait: a quick "try again later" is better than minutes of silence.
//
// Safe for concurrent use.
type Queue struct {
	mu         sync.Mutex
	maxRunning int
	maxWaiting int
	running    int
	waiting    list.List // of *waiter, oldest first
}

type waiter struct {
	ready   chan struct{} // closed when the waiter is given a slot
	granted bool          // set (under mu) just before ready is closed
}

// NewQueue returns a queue that lets maxRunning requests run at once (at
// least 1) and up to maxWaiting more wait (at least 0).
func NewQueue(maxRunning, maxWaiting int) *Queue {
	return &Queue{maxRunning: max(maxRunning, 1), maxWaiting: max(maxWaiting, 0)}
}

// Acquire waits for a slot. It returns ErrQueueFull at once if the line is
// full, or ctx's error if ctx ends while waiting (say, the client gave up).
// After a nil return the caller must call Release when the request ends.
func (q *Queue) Acquire(ctx context.Context) error {
	q.mu.Lock()
	// Go straight in only if nobody is waiting, so no one jumps the line.
	if q.running < q.maxRunning && q.waiting.Len() == 0 {
		q.running++
		q.mu.Unlock()
		return nil
	}
	if q.waiting.Len() >= q.maxWaiting {
		q.mu.Unlock()
		return ErrQueueFull
	}
	w := &waiter{ready: make(chan struct{})}
	elem := q.waiting.PushBack(w)
	q.mu.Unlock()

	select {
	case <-w.ready:
		return nil
	case <-ctx.Done():
		q.mu.Lock()
		defer q.mu.Unlock()
		if w.granted {
			// A slot arrived just as ctx ended. Pass it to the next in line.
			q.releaseLocked()
		} else {
			q.waiting.Remove(elem)
		}
		return ctx.Err()
	}
}

// Release frees the slot taken by a successful Acquire.
func (q *Queue) Release() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.releaseLocked()
}

func (q *Queue) releaseLocked() {
	if q.running > q.maxRunning { // the limit was lowered: shrink first
		q.running--
		return
	}
	if front := q.waiting.Front(); front != nil {
		// Hand the slot straight to the oldest waiter; running stays the same.
		w := q.waiting.Remove(front).(*waiter)
		w.granted = true
		close(w.ready)
		return
	}
	q.running--
}

// SetMaxRunning changes how many requests may run at once (at least 1),
// for when backends are added or removed. Raising it lets waiters in at
// once; lowering it lets running requests finish, admitting no one new
// until the count is under the new limit.
func (q *Queue) SetMaxRunning(n int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.maxRunning = max(n, 1)
	for q.running < q.maxRunning && q.waiting.Len() > 0 {
		w := q.waiting.Remove(q.waiting.Front()).(*waiter)
		w.granted = true
		close(w.ready)
		q.running++
	}
}

// Running returns how many requests hold a slot.
func (q *Queue) Running() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.running
}

// Waiting returns how many requests are waiting for a slot. This is the
// number to scale backends on: it grows only when they're all busy.
func (q *Queue) Waiting() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.waiting.Len()
}
