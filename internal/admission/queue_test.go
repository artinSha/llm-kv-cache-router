package admission

import (
	"context"
	"errors"
	"testing"
	"time"
)

// waitFor polls cond until it's true or a second passes.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 1s")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestQueueRunsUpToLimitThenRefuses(t *testing.T) {
	q := NewQueue(2, 1)
	ctx := context.Background()
	for range 2 {
		if err := q.Acquire(ctx); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() { done <- q.Acquire(ctx) }() // third: waits
	waitFor(t, func() bool { return q.Waiting() == 1 })

	if err := q.Acquire(ctx); !errors.Is(err, ErrQueueFull) { // fourth: line full
		t.Fatalf("got %v, want ErrQueueFull", err)
	}

	q.Release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if q.Running() != 2 || q.Waiting() != 0 {
		t.Fatalf("running=%d waiting=%d, want 2 and 0", q.Running(), q.Waiting())
	}
}

func TestQueueIsFirstComeFirstServed(t *testing.T) {
	q := NewQueue(1, 10)
	ctx := context.Background()
	if err := q.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	order := make(chan int, 3)
	for i := range 3 {
		go func() {
			if err := q.Acquire(ctx); err != nil {
				t.Error(err)
				return
			}
			order <- i
		}()
		waitFor(t, func() bool { return q.Waiting() == i+1 }) // join in order
	}
	for want := range 3 {
		q.Release()
		if got := <-order; got != want {
			t.Fatalf("waiter %d served before waiter %d", got, want)
		}
	}
}

func TestQueueCancelWhileWaiting(t *testing.T) {
	q := NewQueue(1, 5)
	if err := q.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- q.Acquire(ctx) }()
	waitFor(t, func() bool { return q.Waiting() == 1 })

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if q.Waiting() != 0 {
		t.Fatalf("cancelled waiter still in line")
	}
	q.Release()
	if q.Running() != 0 {
		t.Fatalf("running=%d after all released, want 0", q.Running())
	}
}

// Slots are never lost or duplicated when waiters cancel while slots are
// being handed over. Run with -race.
func TestQueueNoLeakUnderChurn(t *testing.T) {
	q := NewQueue(3, 1000)
	done := make(chan struct{})
	for i := range 200 {
		go func() {
			defer func() { done <- struct{}{} }()
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(i%5)*time.Millisecond)
			defer cancel()
			if q.Acquire(ctx) == nil {
				time.Sleep(time.Millisecond)
				q.Release()
			}
		}()
	}
	for range 200 {
		<-done
	}
	if q.Running() != 0 || q.Waiting() != 0 {
		t.Fatalf("running=%d waiting=%d after all done, want 0 and 0", q.Running(), q.Waiting())
	}
}

func TestQueueSetMaxRunning(t *testing.T) {
	q := NewQueue(1, 10)
	ctx := context.Background()
	q.Acquire(ctx)
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- q.Acquire(ctx) }()
	}
	waitFor(t, func() bool { return q.Waiting() == 2 })

	q.SetMaxRunning(3) // room for both waiters now
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if q.Running() != 3 {
		t.Fatalf("running %d, want 3", q.Running())
	}

	q.SetMaxRunning(1)
	go func() { done <- q.Acquire(ctx) }()
	waitFor(t, func() bool { return q.Waiting() == 1 })
	q.Release() // 3 -> 2: still over the limit of 1
	q.Release() // 2 -> 1: at the limit
	if q.Waiting() != 1 {
		t.Fatal("waiter admitted while over the lowered limit")
	}
	q.Release() // 1 -> slot goes to the waiter
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if q.Running() != 1 || q.Waiting() != 0 {
		t.Fatalf("running=%d waiting=%d, want 1 and 0", q.Running(), q.Waiting())
	}
}
