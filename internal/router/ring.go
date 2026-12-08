package router

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"slices"
)

// hashRing spreads keys across backends so that the same key always lands
// on the same backend ("consistent hashing").
//
// Each backend gets many points on a circle of numbers. A key belongs to
// the first point at or after it, going round. When a backend is added or
// removed, only the keys next to its points move; all others stay put.
type hashRing struct {
	points   []ringPoint // sorted by hash
	backends int
}

type ringPoint struct {
	hash    uint64
	backend *Backend
}

// newHashRing places pointsPer points for each backend. More points spread
// keys more evenly.
func newHashRing(backends []*Backend, pointsPer int) *hashRing {
	r := &hashRing{backends: len(backends)}
	for _, b := range backends {
		for i := range pointsPer {
			h := fnv.New64a()
			fmt.Fprintf(h, "%s#%d", b.ID, i)
			r.points = append(r.points, ringPoint{hash: scramble(h.Sum64()), backend: b})
		}
	}
	slices.SortFunc(r.points, func(a, b ringPoint) int {
		if c := cmp.Compare(a.hash, b.hash); c != 0 {
			return c
		}
		return cmp.Compare(a.backend.ID, b.backend.ID) // fixed order if two points collide
	})
	return r
}

// order returns every backend once, starting with the one that owns key
// and continuing round the circle. Callers take the first one that is able
// to accept the request.
func (r *hashRing) order(key uint64) []*Backend {
	key = scramble(key)
	start, _ := slices.BinarySearchFunc(r.points, key, func(p ringPoint, k uint64) int {
		return cmp.Compare(p.hash, k)
	})
	out := make([]*Backend, 0, r.backends)
	seen := make(map[string]bool, r.backends)
	for i := 0; i < len(r.points) && len(out) < r.backends; i++ {
		b := r.points[(start+i)%len(r.points)].backend
		if !seen[b.ID] {
			seen[b.ID] = true
			out = append(out, b)
		}
	}
	return out
}

// scramble mixes all bits of x into all bits of the result (the splitmix64
// finalizer). FNV hashes of short, similar strings like "a#1", "a#2" differ
// mostly in their low bits, which would bunch a backend's points together
// on the circle and give it far more than its share of keys.
func scramble(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return x
}
