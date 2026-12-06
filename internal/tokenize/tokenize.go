// Package tokenize turns text into approximate tokens.
//
// The gateway needs tokens for two reasons: to split a prompt into fixed-size
// blocks for prefix hashing, and to estimate how much prefill work a request
// is. Neither needs the exact tokenizer of the model behind the backend. They
// need something that is:
//
//   - deterministic: the same text always gives the same tokens, so the same
//     prefix always gives the same block hashes;
//   - prefix-stable: if text A is a prefix of text B (at a word boundary), the
//     tokens of A are a prefix of the tokens of B;
//   - roughly the right count: about one token per short word, and one per
//     ~4 characters of long words, which is close to BPE on English text.
//
// Using an approximation means our block boundaries won't line up with
// vLLM's real KV-cache blocks. Matching prefixes still match and differing
// prefixes still differ, which is what routing cares about. Milestone 6
// measures how far off the estimate is against a real backend.
package tokenize

import "unicode"

// maxRunesPerToken caps the length of a token. Long words are split into
// chunks of this many runes, imitating how BPE breaks rare words into
// sub-word pieces.
const maxRunesPerToken = 4

// Tokenize splits s into pseudo-tokens and returns a 32-bit ID for each one.
//
// Rules: whitespace separates tokens and is dropped; each run of letters and
// digits becomes one or more tokens of at most maxRunesPerToken runes; every
// other character (punctuation, symbols) is its own token.
func Tokenize(s string) []uint32 {
	// Pre-size for roughly one token per 4 bytes.
	tokens := make([]uint32, 0, len(s)/4+1)

	// piece accumulates the runes of the token being built. Reused across
	// tokens to avoid allocating per token.
	piece := make([]rune, 0, maxRunesPerToken)
	flush := func() {
		if len(piece) > 0 {
			tokens = append(tokens, hashRunes(piece))
			piece = piece[:0]
		}
	}

	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			flush()
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			piece = append(piece, r)
			if len(piece) == maxRunesPerToken {
				flush()
			}
		default:
			flush()
			piece = append(piece, r)
			flush()
		}
	}
	flush()
	return tokens
}

// Count returns the number of tokens Tokenize would produce for s.
func Count(s string) int {
	return len(Tokenize(s))
}

// hashRunes maps a token's text to a 32-bit ID using FNV-1a. Collisions only
// make two different pieces of text look the same to the prefix hasher. At
// 32 bits that is rare enough not to matter for routing.
func hashRunes(rs []rune) uint32 {
	const (
		offset32 = 2166136261
		prime32  = 16777619
	)
	h := uint32(offset32)
	for _, r := range rs {
		// Hash all four bytes of the rune so non-ASCII text is handled.
		for shift := 0; shift < 32; shift += 8 {
			h ^= uint32(r>>shift) & 0xff
			h *= prime32
		}
	}
	return h
}
