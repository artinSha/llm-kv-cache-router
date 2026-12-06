// Package loadgen replays a trace against the gateway and measures what
// clients experience: time to first token, end-to-end latency, throughput
// and cache hits.
package loadgen

import (
	"math/rand/v2"
	"time"
)

// PoissonArrivals returns n send times, as offsets from the start of the
// run, for a Poisson process with the given mean rate (requests/second).
// Gaps between arrivals are exponentially distributed.
//
// This is what makes the load generator open-loop: send times are fixed
// before the run starts, independent of how fast the system responds. A
// closed-loop generator (send the next request when the previous one
// finishes) slows down when the system slows down, which hides queueing
// delay, the very thing we want to measure near saturation.
//
// The same seed and rate always produce the same schedule.
func PoissonArrivals(n int, rate float64, seed uint64) []time.Duration {
	if n <= 0 || rate <= 0 {
		return nil
	}
	rng := rand.New(rand.NewPCG(seed, 0x6172726976616c))
	out := make([]time.Duration, n)
	var t float64 // seconds
	for i := range out {
		out[i] = time.Duration(t * float64(time.Second))
		t += rng.ExpFloat64() / rate
	}
	return out
}
