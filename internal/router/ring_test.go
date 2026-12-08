package router

import "testing"

// spread returns n well-mixed keys.
func spread(n int) []uint64 {
	keys := make([]uint64, n)
	for i := range keys {
		keys[i] = uint64(i+1) * 0x9E3779B97F4A7C15
	}
	return keys
}

func TestHashRingOrderListsEachBackendOnce(t *testing.T) {
	r := newHashRing(backends("a", "b", "c"), 50)
	for _, k := range spread(100) {
		got := r.order(k)
		if len(got) != 3 {
			t.Fatalf("order has %d backends, want 3", len(got))
		}
		seen := map[string]bool{}
		for _, b := range got {
			if seen[b.ID] {
				t.Fatalf("backend %s listed twice", b.ID)
			}
			seen[b.ID] = true
		}
	}
}

func TestHashRingSpreadsKeys(t *testing.T) {
	r := newHashRing(backends("a", "b", "c", "d"), 100)
	counts := map[string]int{}
	for _, k := range spread(4000) {
		counts[r.order(k)[0].ID]++
	}
	for id, n := range counts {
		if n < 600 || n > 1400 { // fair share is 1000
			t.Errorf("backend %s owns %d of 4000 keys", id, n)
		}
	}
}

// Removing a backend moves only the keys it owned.
func TestHashRingStableWhenBackendLeaves(t *testing.T) {
	all := backends("a", "b", "c", "d", "e")
	full := newHashRing(all, 100)
	without := newHashRing([]*Backend{all[0], all[1], all[3], all[4]}, 100)

	for _, k := range spread(2000) {
		before, after := full.order(k)[0].ID, without.order(k)[0].ID
		if before != "c" && before != after {
			t.Fatalf("key owned by %s moved to %s when c left", before, after)
		}
	}
}
