package router

import (
	"fmt"
	"testing"
)

var _ Observer = (*PrefixAware)(nil)

// prompt builds block hashes for a prompt made of a shared opening of
// `shared` blocks (identified by tag) followed by `own` session blocks.
// Hashes are synthetic, but chained like real ones: block i's hash
// depends on everything before it.
func prompt(tag string, shared int, session string, own int) *Request {
	var hashes []uint64
	h := uint64(1469598103934665603)
	mix := func(s string) {
		for _, c := range []byte(s) {
			h ^= uint64(c)
			h *= 1099511628211
		}
		hashes = append(hashes, h)
	}
	for i := range shared {
		mix(fmt.Sprintf("%s/%d", tag, i))
	}
	for i := range own {
		mix(fmt.Sprintf("%s/%d", session, i))
	}
	return &Request{PromptTokens: 16 * len(hashes), BlockHashes: hashes}
}

// send picks a backend and marks the request started, as the gateway does.
func send(t *testing.T, p *PrefixAware, req *Request, bs []*Backend) *Backend {
	t.Helper()
	b, err := p.Pick(req, bs)
	if err != nil {
		t.Fatal(err)
	}
	p.Started(b, req)
	return b
}

func TestPrefixFollowsSession(t *testing.T) {
	p := NewPrefixAware(DefaultPrefixConfig())
	bs := backends("a", "b", "c", "d")

	// Turn 1 of several sessions, each finishing before the next turn.
	first := map[string]string{}
	for s := range 8 {
		sess := fmt.Sprintf("s%d", s)
		req := prompt("agentX", 10, sess, 5)
		b := send(t, p, req, bs)
		p.Finished(b, req, nil)
		first[sess] = b.ID
	}
	// Turn 2 extends turn 1; it must go where turn 1 went.
	for s := range 8 {
		sess := fmt.Sprintf("s%d", s)
		req := prompt("agentX", 10, sess, 9)
		b := send(t, p, req, bs)
		p.Finished(b, req, nil)
		if b.ID != first[sess] {
			t.Errorf("%s turn 2 went to %s, turn 1 to %s", sess, b.ID, first[sess])
		}
	}
	if d := p.Decisions(); d.Match < 8 {
		t.Errorf("decisions %+v, want >= 8 matches", d)
	}
}

// New sessions of the same agent type hash to the same backend, where the
// shared system prompt already is.
func TestPrefixHashesSameOpeningTogether(t *testing.T) {
	cfg := DefaultPrefixConfig()
	cfg.LoadFactor = 100      // no load pressure in this test
	cfg.MinMatchBlocks = 1000 // never follow a match: test the ring alone
	p := NewPrefixAware(cfg)
	bs := backends("a", "b", "c", "d")

	got := map[string]bool{}
	for s := range 10 {
		req := prompt("agentY", 6, fmt.Sprintf("s%d", s), 3)
		b, _ := p.Pick(req, bs)
		got[b.ID] = true
	}
	if len(got) != 1 {
		t.Errorf("same opening spread over %d backends, want 1", len(got))
	}

	// Different openings should spread over several backends.
	spread := map[string]bool{}
	for typ := range 40 {
		b, _ := p.Pick(prompt(fmt.Sprintf("type%d", typ), 6, "s", 1), bs)
		spread[b.ID] = true
	}
	if len(spread) < 3 {
		t.Errorf("40 different openings used only %d of 4 backends", len(spread))
	}
}

// A one-block shared opening is too short to follow.
func TestPrefixIgnoresShortMatches(t *testing.T) {
	p := NewPrefixAware(DefaultPrefixConfig()) // MinMatchBlocks 4
	bs := backends("a", "b", "c", "d")
	send(t, p, prompt("boiler", 1, "first", 10), bs)
	p.Pick(prompt("boiler", 1, "other", 10), bs)
	if d := p.Decisions(); d.Match != 0 {
		t.Fatalf("followed a 1-block match: %+v", d)
	}
}

// With every request sharing one hot prefix, the load bound must spread
// them instead of piling them on the backend that holds the prefix.
func TestPrefixBoundedLoadSpreadsHotPrefix(t *testing.T) {
	for _, tc := range []struct {
		factor  float64
		maxLoad int
	}{
		{1.0, 5},  // ceil(1.0 × 20/4) = 5
		{1.25, 7}, // ceil(1.25 × 20/4) = 7 at the end; never above
		{2.0, 10},
	} {
		cfg := DefaultPrefixConfig()
		cfg.LoadFactor = tc.factor
		p := NewPrefixAware(cfg)
		bs := backends("a", "b", "c", "d")

		// 20 concurrent requests for the same hot prefix, none finishing.
		counts := map[string]int{}
		for i := range 20 {
			b := send(t, p, prompt("hot", 20, fmt.Sprintf("u%d", i), 2), bs)
			counts[b.ID]++
		}
		for id, n := range counts {
			if n > tc.maxLoad {
				t.Errorf("factor %.2f: backend %s has %d in flight, bound %d", tc.factor, id, n, tc.maxLoad)
			}
		}
		if tc.factor == 1.0 && len(counts) != 4 {
			t.Errorf("factor 1.0 used %d backends, want all 4", len(counts))
		}
	}
}

// When a busy backend frees up, its cache match is followed again.
func TestPrefixMatchReturnsAfterLoadDrops(t *testing.T) {
	cfg := DefaultPrefixConfig()
	cfg.LoadFactor = 1.0
	p := NewPrefixAware(cfg)
	bs := backends("a", "b")

	turn1 := prompt("t", 10, "s", 4)
	home := send(t, p, turn1, bs)
	// Fill the home backend so it's over the bound.
	filler := []*Request{turn1}
	for i := range 3 {
		r := prompt("other", 10, fmt.Sprint(i), 1)
		p.Started(home, r)
		filler = append(filler, r)
	}
	if b, _ := p.Pick(prompt("t", 10, "s", 6), bs); b.ID == home.ID {
		t.Fatal("picked an over-bound backend")
	}
	if p.Decisions().Overruled == 0 {
		t.Error("skipped match not counted as overruled")
	}
	for _, r := range filler {
		p.Finished(home, r, nil)
	}
	if b, _ := p.Pick(prompt("t", 10, "s", 6), bs); b.ID != home.ID {
		t.Fatalf("after load dropped, picked %s, want %s", b.ID, home.ID)
	}
}

func TestPrefixRemoveForgetsBackend(t *testing.T) {
	cfg := DefaultPrefixConfig()
	cfg.LoadFactor = 100
	p := NewPrefixAware(cfg)
	bs := backends("a", "b", "c")
	req := prompt("t", 10, "s", 4)
	b := send(t, p, req, bs)
	p.Finished(b, req, nil)

	p.Index().Remove(b.ID)
	p.Pick(prompt("t", 10, "s", 6), bs)
	if d := p.Decisions(); d.Match != 0 {
		t.Fatalf("still followed a removed backend's cache: %+v", d)
	}
}

func TestPrefixDeterministic(t *testing.T) {
	run := func() string {
		p := NewPrefixAware(DefaultPrefixConfig())
		bs := backends("a", "b", "c", "d")
		out := ""
		for i := range 50 {
			req := prompt(fmt.Sprintf("t%d", i%3), 8, fmt.Sprintf("s%d", i%7), i%5)
			b := send(t, p, req, bs)
			if i%2 == 0 {
				p.Finished(b, req, nil)
			}
			out += b.ID
		}
		return out
	}
	if a, b := run(), run(); a != b {
		t.Fatalf("same sequence, different choices:\n%s\n%s", a, b)
	}
}

func TestPrefixNoBlocksGoesLeastLoaded(t *testing.T) {
	p := NewPrefixAware(DefaultPrefixConfig())
	bs := backends("a", "b")
	p.Started(bs[0], &Request{})
	if b, _ := p.Pick(&Request{}, bs); b.ID != "b" {
		t.Fatalf("picked %s, want the idle backend b", b.ID)
	}
}

// The estimate counts, per request, the blocks the index expected the
// chosen backend to hold: none for a session's first turn, all of the
// earlier turn's blocks for the next.
func TestPrefixEstimate(t *testing.T) {
	p := NewPrefixAware(DefaultPrefixConfig())
	bs := backends("a", "b", "c")
	first := prompt("sys", 6, "s1", 2) // 8 blocks
	b := send(t, p, first, bs)
	p.Finished(b, first, nil)
	next := prompt("sys", 6, "s1", 4) // the same 8 blocks, then 2 more
	b = send(t, p, next, bs)
	p.Finished(b, next, nil)

	got := p.Estimate()
	want := Estimate{Blocks: 8 + 10, CachedBlocks: 0 + 8}
	if got != want {
		t.Fatalf("Estimate() = %+v, want %+v", got, want)
	}
	if r := got.HitRate(); r != 8.0/18 {
		t.Errorf("HitRate() = %v, want %v", r, 8.0/18)
	}
}
