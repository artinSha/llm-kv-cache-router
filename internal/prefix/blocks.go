// Package prefix computes block hashes for prefix-aware routing.
//
// A prompt's tokens are split into fixed-size blocks. Each block gets a hash
// that covers the block's tokens *and* the hash of the block before it:
//
//	h[0] = H(seed, block0)
//	h[i] = H(h[i-1], block_i)
//
// Because of this chaining, h[i] identifies the whole prefix of
// (i+1)*blockSize tokens, not just block i. Two prompts share their first k
// hashes exactly when they share their first k*blockSize tokens. So finding
// the longest cached prefix is just "how many leading hashes does a backend
// already hold?", with no need to compare token sequences.
//
// vLLM's automatic prefix caching uses the same scheme for its KV-cache
// blocks, which is why the fake backend uses this package for its own cache.
package prefix

// DefaultBlockSize is the number of tokens per block. vLLM uses 16 for its
// KV-cache blocks. Smaller blocks track the cache more precisely but cost
// more hashes and index entries per request.
const DefaultBlockSize = 16

// FNV-1a 64-bit constants.
const (
	offset64 = 14695981039346656037
	prime64  = 1099511628211
)

// BlockHashes returns one chained hash per *full* block of tokens. A trailing
// partial block gets no hash: a backend only caches full blocks, so a partial
// block can never be a cache hit.
//
// It returns nil if blockSize < 1.
//
// Hashes are 64-bit, so the chance that two different prefixes collide is
// small enough to ignore. A collision would only cause one mis-routed request.
func BlockHashes(tokens []uint32, blockSize int) []uint64 {
	if blockSize < 1 {
		return nil
	}
	n := len(tokens) / blockSize
	hashes := make([]uint64, n)

	parent := uint64(offset64)
	for i := range n {
		// Start a fresh FNV state, mix in the parent hash, then the block's
		// tokens. For block 0 the "parent" is just the FNV offset, a fixed seed.
		h := mix64(offset64, parent)
		for _, tok := range tokens[i*blockSize : (i+1)*blockSize] {
			h = mix32(h, tok)
		}
		hashes[i] = h
		parent = h
	}
	return hashes
}

// mix64 feeds the 8 bytes of v into an FNV-1a hash state.
func mix64(h, v uint64) uint64 {
	for shift := 0; shift < 64; shift += 8 {
		h ^= (v >> shift) & 0xff
		h *= prime64
	}
	return h
}

// mix32 feeds the 4 bytes of v into an FNV-1a hash state.
func mix32(h uint64, v uint32) uint64 {
	for shift := 0; shift < 32; shift += 8 {
		h ^= uint64(v>>shift) & 0xff
		h *= prime64
	}
	return h
}

// CommonPrefixBlocks returns how many leading hashes a and b share. It is a
// convenience for tests and analysis. Thanks to chaining, comparing hashes
// one by one from the start is enough.
func CommonPrefixBlocks(a, b []uint64) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}
