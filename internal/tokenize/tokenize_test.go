package tokenize

import (
	"slices"
	"testing"
)

func TestTokenizeCounts(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"   \n\t", 0},
		{"hello", 2},                // "hell" + "o"
		{"the cat sat", 3},          // short words are one token each
		{"a, b.", 4},                // punctuation is its own token
		{"internationalization", 5}, // 20 runes -> 5 chunks of 4
		{"héllo wörld", 4},          // non-ASCII letters count as letters
	}
	for _, c := range cases {
		if got := Count(c.in); got != c.want {
			t.Errorf("Count(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestTokenizeDeterministic(t *testing.T) {
	s := "You are a helpful assistant. Use the tools when needed."
	if !slices.Equal(Tokenize(s), Tokenize(s)) {
		t.Fatal("Tokenize is not deterministic")
	}
}

// Whitespace layout should not change tokens: prompts that differ only in
// spacing should still share a prefix.
func TestTokenizeIgnoresWhitespaceLayout(t *testing.T) {
	a := Tokenize("call the  tool\nnow")
	b := Tokenize("call the tool now")
	if !slices.Equal(a, b) {
		t.Fatalf("whitespace changed tokens: %v vs %v", a, b)
	}
}

// Appending text at a word boundary must keep the earlier tokens unchanged.
// Prefix routing depends on this.
func TestTokenizePrefixStable(t *testing.T) {
	base := "system: you are an agent. user: list the files"
	longer := base + " and then summarize them"
	a, b := Tokenize(base), Tokenize(longer)
	if !slices.Equal(a, b[:len(a)]) {
		t.Fatal("tokens of a prefix are not a prefix of the tokens")
	}
}

func TestTokenizeDistinguishesText(t *testing.T) {
	if slices.Equal(Tokenize("read file"), Tokenize("write file")) {
		t.Fatal("different text produced identical tokens")
	}
}
