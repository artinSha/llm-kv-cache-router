package prefix

import "testing"

func seq(start, n int) []uint32 {
	out := make([]uint32, n)
	for i := range out {
		out[i] = uint32(start + i)
	}
	return out
}

func TestBlockHashesCountsFullBlocksOnly(t *testing.T) {
	cases := []struct{ tokens, block, want int }{
		{0, 16, 0},
		{15, 16, 0},
		{16, 16, 1},
		{47, 16, 2},
		{48, 16, 3},
		{10, 1, 10},
	}
	for _, c := range cases {
		if got := len(BlockHashes(seq(0, c.tokens), c.block)); got != c.want {
			t.Errorf("%d tokens, block %d: got %d hashes, want %d", c.tokens, c.block, got, c.want)
		}
	}
	if BlockHashes(seq(0, 32), 0) != nil {
		t.Error("blockSize 0 should return nil")
	}
}

func TestSharedPrefixSharesLeadingHashes(t *testing.T) {
	// Same first 40 tokens, then they diverge. With block size 16 that is
	// 2 full shared blocks; block 2 contains the divergence.
	a := append(seq(0, 40), seq(1000, 24)...)
	b := append(seq(0, 40), seq(2000, 24)...)
	ha, hb := BlockHashes(a, 16), BlockHashes(b, 16)
	if got := CommonPrefixBlocks(ha, hb); got != 2 {
		t.Fatalf("common prefix blocks = %d, want 2", got)
	}
}

// Chaining means a change in an early block changes every later hash, even
// if the later blocks have identical tokens.
func TestChainingPropagatesEarlyDifference(t *testing.T) {
	a := seq(0, 64)
	b := seq(0, 64)
	b[3] = 9999
	ha, hb := BlockHashes(a, 16), BlockHashes(b, 16)
	for i := range ha {
		if ha[i] == hb[i] {
			t.Errorf("block %d hash equal despite difference in block 0", i)
		}
	}
}

// Identical blocks at different positions must hash differently, otherwise
// a repeated chunk of text could look like a cached prefix.
func TestSameBlockDifferentPositionDiffers(t *testing.T) {
	block := seq(0, 16)
	tokens := append(append([]uint32{}, block...), block...)
	h := BlockHashes(tokens, 16)
	if h[0] == h[1] {
		t.Fatal("repeated block at different position produced same hash")
	}
}
