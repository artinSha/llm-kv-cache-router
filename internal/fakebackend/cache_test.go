package fakebackend

import "testing"

func TestBlockCacheHitsLeadingPrefix(t *testing.T) {
	c := NewBlockCache(100)
	if got := c.Access([]uint64{1, 2, 3}); got != 0 {
		t.Fatalf("cold access hit %d blocks, want 0", got)
	}
	// Same first two blocks, then a new one.
	if got := c.Access([]uint64{1, 2, 9}); got != 2 {
		t.Fatalf("hit %d blocks, want 2", got)
	}
	if got := c.Access([]uint64{1, 2, 3, 4}); got != 3 {
		t.Fatalf("hit %d blocks, want 3", got)
	}
}

func TestBlockCacheStopsAtFirstMiss(t *testing.T) {
	c := NewBlockCache(100)
	c.Access([]uint64{2, 3})
	// Block 1 is missing, so cached blocks 2 and 3 don't count.
	if got := c.Access([]uint64{1, 2, 3}); got != 0 {
		t.Fatalf("hit %d blocks, want 0", got)
	}
}

func TestBlockCacheEvictsLRU(t *testing.T) {
	c := NewBlockCache(4)
	c.Access([]uint64{10, 11})
	c.Access([]uint64{20, 21})
	c.Access([]uint64{10, 11}) // session 10 is now most recent
	c.Access([]uint64{30, 31}) // evicts session 20
	if c.Len() != 4 {
		t.Fatalf("len = %d, want 4", c.Len())
	}
	if got := c.Access([]uint64{10, 11}); got != 2 {
		t.Errorf("recent session hit %d, want 2", got)
	}
	if got := c.Access([]uint64{20, 21}); got != 0 {
		t.Errorf("evicted session hit %d, want 0", got)
	}
}

// When a request is larger than the remaining space, the tail of its
// prefix should be evicted, not the head.
func TestBlockCacheEvictsTailBeforeHead(t *testing.T) {
	c := NewBlockCache(3)
	c.Access([]uint64{1, 2, 3, 4, 5})
	if got := c.Access([]uint64{1, 2, 3, 4, 5}); got != 3 {
		t.Fatalf("hit %d blocks, want 3 (head of prefix kept)", got)
	}
}

func TestBlockCacheDisabled(t *testing.T) {
	c := NewBlockCache(0)
	c.Access([]uint64{1, 2})
	if got := c.Access([]uint64{1, 2}); got != 0 {
		t.Fatalf("disabled cache hit %d blocks", got)
	}
}
