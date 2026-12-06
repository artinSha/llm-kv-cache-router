package router

import (
	"errors"
	"sync"
	"testing"
)

func backends(ids ...string) []*Backend {
	out := make([]*Backend, len(ids))
	for i, id := range ids {
		out[i] = &Backend{ID: id, URL: "http://" + id}
	}
	return out
}

func TestRoundRobinCycles(t *testing.T) {
	rr := NewRoundRobin()
	bs := backends("a", "b", "c")
	want := []string{"a", "b", "c", "a", "b", "c", "a"}
	for i, w := range want {
		b, err := rr.Pick(&Request{}, bs)
		if err != nil {
			t.Fatal(err)
		}
		if b.ID != w {
			t.Fatalf("pick %d = %s, want %s", i, b.ID, w)
		}
	}
}

func TestRoundRobinNoBackends(t *testing.T) {
	if _, err := NewRoundRobin().Pick(&Request{}, nil); !errors.Is(err, ErrNoBackends) {
		t.Fatalf("err = %v, want ErrNoBackends", err)
	}
}

// Under concurrency every backend should still get exactly its share.
func TestRoundRobinConcurrentEvenSpread(t *testing.T) {
	rr := NewRoundRobin()
	bs := backends("a", "b", "c", "d")
	const perWorker, workers = 1000, 8

	var mu sync.Mutex
	counts := map[string]int{}
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			local := map[string]int{}
			for range perWorker {
				b, _ := rr.Pick(&Request{}, bs)
				local[b.ID]++
			}
			mu.Lock()
			for k, v := range local {
				counts[k] += v
			}
			mu.Unlock()
		})
	}
	wg.Wait()

	want := perWorker * workers / len(bs)
	for _, b := range bs {
		if counts[b.ID] != want {
			t.Errorf("%s got %d picks, want %d", b.ID, counts[b.ID], want)
		}
	}
}
