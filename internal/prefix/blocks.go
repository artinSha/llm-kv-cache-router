// Package prefix finds how much of a prompt's start a server already has
// cached.
//
// A prompt's tokens are cut into fixed-size blocks, and each block gets a
// hash that also covers every block before it:
//
//	hash[0] = H(block 0)
//	hash[i] = H(hash[i-1], block i)
//
// So hash[i] stands for the whole prompt start up to block i. Two prompts
// share their first k hashes exactly when they share their first k blocks,
// and "how much of this prompt is cached?" becomes "how many of its hashes,
// from the start, does the cache hold?". vLLM uses the same scheme.
package prefix

// DefaultBlockSize is the number of tokens per block (vLLM also uses 16).
const DefaultBlockSize = 16

// FNV-1a 64-bit hash constants.
const (
	offset64 = 14695981039346656037
	prime64  = 1099511628211
)

// BlockHashes returns one hash per full block of tokens. A leftover partial
// block at the end gets no hash, because servers only cache full blocks.
// It returns nil if blockSize < 1.
func BlockHashes(tokens []uint32, blockSize int) []uint64 {
	if blockSize < 1 {
		return nil
	}
	n := len(tokens) / blockSize
	hashes := make([]uint64, n)

	parent := uint64(offset64) // block 0 has no parent; use a fixed seed
	for i := range n {
		h := mix64(offset64, parent)
		for _, tok := range tokens[i*blockSize : (i+1)*blockSize] {
			h = mix32(h, tok)
		}
		hashes[i] = h
		parent = h
	}
	return hashes
}

// mix64 adds the 8 bytes of v to hash state h.
func mix64(h, v uint64) uint64 {
	for shift := 0; shift < 64; shift += 8 {
		h ^= (v >> shift) & 0xff
		h *= prime64
	}
	return h
}

// mix32 adds the 4 bytes of v to hash state h.
func mix32(h uint64, v uint32) uint64 {
	for shift := 0; shift < 32; shift += 8 {
		h ^= uint64(v>>shift) & 0xff
		h *= prime64
	}
	return h
}

// CommonPrefixBlocks returns how many hashes a and b share from the start.
func CommonPrefixBlocks(a, b []uint64) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}
