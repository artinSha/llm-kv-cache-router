// Package fakebackend is a stand-in inference server. It speaks the OpenAI
// API and simulates latency with a simple cost model, including a prefix
// cache, so routing can be developed and tested without GPUs.
package fakebackend

import (
	"container/list"
	"sync"
)

// BlockCache is an LRU set of prefix block hashes (see package prefix). It
// stands in for the KV cache of a real inference server, which holds a
// fixed number of KV blocks and evicts the least recently used ones.
type BlockCache struct {
	mu       sync.Mutex
	capacity int
	// order holds hashes from most recently used (front) to least (back).
	order *list.List
	items map[uint64]*list.Element
}

// NewBlockCache returns a cache holding at most capacity blocks. A
// capacity of 0 disables caching: every lookup misses.
func NewBlockCache(capacity int) *BlockCache {
	return &BlockCache{
		capacity: max(capacity, 0),
		order:    list.New(),
		items:    make(map[uint64]*list.Element),
	}
}

// Access looks up a request's chained block hashes and returns how many
// leading blocks were cached. It then records all of the request's blocks
// as cached and most recently used, as a server does once it has computed
// them.
//
// Only the leading run counts as a hit. Because hashes are chained, a hit
// on block i after a miss on an earlier block is impossible in a
// consistent cache, and if it did happen (the earlier block was evicted) a
// real server couldn't use it either: attention needs every earlier block.
func (c *BlockCache) Access(hashes []uint64) (hitBlocks int) {
	if c.capacity == 0 {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, h := range hashes {
		if _, ok := c.items[h]; !ok {
			break
		}
		hitBlocks++
	}

	// Touch blocks from last to first, so block 0 ends up most recently
	// used and the request's *last* blocks are evicted first. Evicting
	// from the end only shortens the cached prefix, while evicting block 0
	// would make every later block useless. vLLM frees blocks in the same
	// reverse order for the same reason.
	for i := len(hashes) - 1; i >= 0; i-- {
		h := hashes[i]
		if el, ok := c.items[h]; ok {
			c.order.MoveToFront(el)
			continue
		}
		c.items[h] = c.order.PushFront(h)
		if c.order.Len() > c.capacity {
			oldest := c.order.Back()
			c.order.Remove(oldest)
			delete(c.items, oldest.Value.(uint64))
		}
	}
	return hitBlocks
}

// Len returns how many blocks are cached.
func (c *BlockCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}
