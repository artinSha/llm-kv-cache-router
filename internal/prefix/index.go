package prefix

import "sync"

// Index is the gateway's guess at what each backend has cached. The gateway
// can't look inside a backend's cache, so it remembers which prompts it sent
// where and assumes each backend keeps the most recent ones, up to a fixed
// size (one LRU per backend).
//
// The guess can be wrong: a backend may have dropped blocks the index still
// lists, and it may hold blocks from traffic that didn't pass through this
// gateway. A wrong guess only costs a cache miss, never a wrong answer.
//
// Safe for concurrent use.
type Index struct {
	mu       sync.Mutex
	capacity int
	backends map[string]*LRU
}

// NewIndex returns an index that assumes each backend caches up to capacity
// blocks. This should match the backends' real cache size.
func NewIndex(capacity int) *Index {
	return &Index{capacity: capacity, backends: make(map[string]*LRU)}
}

// Match returns how many blocks at the start of hashes backend id is
// thought to hold.
func (ix *Index) Match(id string, hashes []uint64) int {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if c, ok := ix.backends[id]; ok {
		return c.Match(hashes)
	}
	return 0
}

// Record notes that a prompt with these hashes was sent to backend id.
func (ix *Index) Record(id string, hashes []uint64) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	c, ok := ix.backends[id]
	if !ok {
		c = NewLRU(ix.capacity)
		ix.backends[id] = c
	}
	c.Add(hashes)
}

// Remove forgets backend id. Call it when a backend leaves or restarts with
// an empty cache, so requests aren't steered toward a cache that's gone.
func (ix *Index) Remove(id string) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	delete(ix.backends, id)
}

// Blocks returns how many blocks backend id is thought to hold.
func (ix *Index) Blocks(id string) int {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if c, ok := ix.backends[id]; ok {
		return c.Len()
	}
	return 0
}
