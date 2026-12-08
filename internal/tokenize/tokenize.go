// Package tokenize splits text into approximate tokens.
//
// The gateway needs tokens to find shared prompt starts and to estimate
// request cost. It doesn't need the model's exact tokenizer, only one that:
//   - always gives the same tokens for the same text,
//   - gives a prompt's tokens as the first tokens of any longer prompt
//     that starts with it,
//   - gives roughly the right number of tokens.
//
// Real servers split text differently, so token counts here are estimates.
package tokenize

import "unicode"

// maxRunesPerToken is the longest a token can be. Longer words are cut
// into pieces, much as real tokenizers split rare words.
const maxRunesPerToken = 4

// Tokenize splits s into tokens and returns a number identifying each one.
//
// Spaces separate tokens and are dropped. A run of letters and digits
// becomes one token per 4 characters. Every other character (punctuation,
// symbols) is a token on its own.
func Tokenize(s string) []uint32 {
	tokens := make([]uint32, 0, len(s)/4+1)
	piece := make([]rune, 0, maxRunesPerToken) // the token being built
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

// Count returns the number of tokens in s.
func Count(s string) int {
	return len(Tokenize(s))
}

// hashRunes turns a token's text into a number (FNV-1a hash). Two different
// texts rarely get the same number, and when they do it only makes two
// prompts look slightly more alike than they are.
func hashRunes(rs []rune) uint32 {
	const (
		offset32 = 2166136261
		prime32  = 16777619
	)
	h := uint32(offset32)
	for _, r := range rs {
		for shift := 0; shift < 32; shift += 8 {
			h ^= uint32(r>>shift) & 0xff
			h *= prime32
		}
	}
	return h
}
