// Package loadgen replays a trace against the gateway and measures what
// clients see: time to first token, total time, throughput and cache hits
// (see docs/GLOSSARY.md).
package loadgen

import (
	"math/rand/v2"
	"time"
)

// PoissonArrivals returns n random send times (as offsets from the start)
// averaging rate requests per second, like independent users arriving.
//
// Times are fixed before the run, whatever the system's speed ("open-loop"
// in docs/GLOSSARY.md), so a slow system builds up a queue and the delay
// shows in the results. The same seed and rate give the same times.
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
