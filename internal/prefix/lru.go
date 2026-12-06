package prefix

import "container/list"

// LRU is a fixed-size set of block hashes that drops the least recently
// used block when full. It models a server's KV cache (see
// docs/GLOSSARY.md). Not safe for concurrent use.
type LRU struct {
	capacity int
	order    *list.List               // most recently used at the front
	items    map[uint64]*list.Element // hash -> its place in order
}

// NewLRU returns an LRU that holds up to capacity blocks (0 = holds nothing).
func NewLRU(capacity int) *LRU {
	return &LRU{
		capacity: max(capacity, 0),
		order:    list.New(),
		items:    make(map[uint64]*list.Element),
	}
}

// Match returns how many blocks at the start of hashes are held. It stops
// at the first missing block, because a block is only usable if all blocks
// before it are cached. It doesn't count as a use of the blocks.
func (c *LRU) Match(hashes []uint64) int {
	n := 0
	for _, h := range hashes {
		if _, ok := c.items[h]; !ok {
			break
		}
		n++
	}
	return n
}

// Add marks hashes as held and most recently used, dropping old blocks if
// over capacity.
//
// Blocks are touched last to first, so the first block ends up the most
// recently used. When space runs out, a prompt loses blocks from its end,
// which only shortens what can be reused; losing the first block would
// make all the others useless.
func (c *LRU) Add(hashes []uint64) {
	if c.capacity == 0 {
		return
	}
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
}

// Len returns how many blocks are held.
func (c *LRU) Len() int { return c.order.Len() }
