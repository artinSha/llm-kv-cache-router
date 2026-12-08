package prefix

import (
	"sync"
	"testing"
)

func TestIndexPerBackend(t *testing.T) {
	ix := NewIndex(100)
	ix.Record("a", []uint64{1, 2, 3})
	ix.Record("b", []uint64{1, 9})

	if got := ix.Match("a", []uint64{1, 2, 3, 4}); got != 3 {
		t.Errorf("a matches %d, want 3", got)
	}
	if got := ix.Match("b", []uint64{1, 2, 3, 4}); got != 1 {
		t.Errorf("b matches %d, want 1", got)
	}
	if got := ix.Match("unknown", []uint64{1}); got != 0 {
		t.Errorf("unknown backend matches %d", got)
	}
}

// Each backend has its own capacity, like each server has its own cache.
func TestIndexCapacityPerBackend(t *testing.T) {
	ix := NewIndex(2)
	ix.Record("a", []uint64{1, 2})
	ix.Record("b", []uint64{3, 4})
	ix.Record("a", []uint64{5, 6}) // evicts a's 1, 2 only
	if ix.Match("a", []uint64{1}) != 0 || ix.Match("b", []uint64{3, 4}) != 2 {
		t.Fatal("eviction crossed backends")
	}
	if ix.Blocks("a") != 2 || ix.Blocks("b") != 2 {
		t.Fatalf("blocks a=%d b=%d", ix.Blocks("a"), ix.Blocks("b"))
	}
}

func TestIndexRemove(t *testing.T) {
	ix := NewIndex(10)
	ix.Record("a", []uint64{1, 2})
	ix.Remove("a")
	if ix.Match("a", []uint64{1, 2}) != 0 || ix.Blocks("a") != 0 {
		t.Fatal("removed backend still matches")
	}
}

func TestIndexConcurrent(t *testing.T) {
	ix := NewIndex(1000)
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			id := string(rune('a' + w%3))
			for i := range 500 {
				ix.Record(id, []uint64{uint64(i), uint64(i + 1)})
				ix.Match(id, []uint64{uint64(i)})
			}
		})
	}
	wg.Wait()
}
