package prefix

import "testing"

// access is Match then Add, which is how a server uses its cache.
func access(c *LRU, hashes []uint64) int {
	n := c.Match(hashes)
	c.Add(hashes)
	return n
}

func TestLRUHitsLeadingPrefix(t *testing.T) {
	c := NewLRU(100)
	if got := access(c, []uint64{1, 2, 3}); got != 0 {
		t.Fatalf("cold access hit %d blocks, want 0", got)
	}
	if got := access(c, []uint64{1, 2, 9}); got != 2 {
		t.Fatalf("hit %d blocks, want 2", got)
	}
	if got := access(c, []uint64{1, 2, 3, 4}); got != 3 {
		t.Fatalf("hit %d blocks, want 3", got)
	}
}

func TestLRUStopsAtFirstMiss(t *testing.T) {
	c := NewLRU(100)
	c.Add([]uint64{2, 3})
	if got := c.Match([]uint64{1, 2, 3}); got != 0 {
		t.Fatalf("hit %d blocks, want 0", got)
	}
}

func TestLRUMatchDoesNotTouch(t *testing.T) {
	c := NewLRU(2)
	c.Add([]uint64{1})
	c.Add([]uint64{2})
	c.Match([]uint64{1}) // must not make 1 most recent
	c.Add([]uint64{3})   // so 1 is evicted
	if c.Match([]uint64{1}) != 0 || c.Match([]uint64{2}) != 1 {
		t.Fatal("Match changed recency")
	}
}

func TestLRUEvictsLeastRecent(t *testing.T) {
	c := NewLRU(4)
	access(c, []uint64{10, 11})
	access(c, []uint64{20, 21})
	access(c, []uint64{10, 11})
	access(c, []uint64{30, 31}) // evicts 20, 21
	if c.Len() != 4 {
		t.Fatalf("len = %d, want 4", c.Len())
	}
	if got := c.Match([]uint64{10, 11}); got != 2 {
		t.Errorf("recent prefix hit %d, want 2", got)
	}
	if got := c.Match([]uint64{20, 21}); got != 0 {
		t.Errorf("evicted prefix hit %d, want 0", got)
	}
}

func TestLRUEvictsTailBeforeHead(t *testing.T) {
	c := NewLRU(3)
	c.Add([]uint64{1, 2, 3, 4, 5})
	if got := c.Match([]uint64{1, 2, 3, 4, 5}); got != 3 {
		t.Fatalf("hit %d blocks, want 3 (head of prefix kept)", got)
	}
}

func TestLRUZeroCapacity(t *testing.T) {
	c := NewLRU(0)
	c.Add([]uint64{1, 2})
	if c.Match([]uint64{1, 2}) != 0 || c.Len() != 0 {
		t.Fatal("zero-capacity LRU held blocks")
	}
}
