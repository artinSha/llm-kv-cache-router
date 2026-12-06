package loadgen

import (
	"math"
	"slices"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/trace"
)

// Latency holds latency percentiles in milliseconds.
type Latency struct {
	Mean float64 `json:"mean_ms"`
	P50  float64 `json:"p50_ms"`
	P90  float64 `json:"p90_ms"`
	P99  float64 `json:"p99_ms"`
	Max  float64 `json:"max_ms"`
}

// Summary aggregates the non-warmup results of one run.
type Summary struct {
	// Label names the run, typically the routing policy.
	Label string `json:"label"`
	// TargetRate is the configured request rate (requests/second).
	TargetRate float64 `json:"target_rate"`

	Requests int `json:"requests"` // non-warmup requests scheduled
	OK       int `json:"ok"`
	Errors   int `json:"errors"`  // includes Dropped
	Dropped  int `json:"dropped"` // dropped by the generator at max in-flight

	// DurationSec spans from the first measured request's scheduled send
	// to the last one's completion.
	DurationSec float64 `json:"duration_sec"`
	// Throughput is successful requests per second over DurationSec.
	Throughput float64 `json:"throughput_rps"`
	// OutputTokensPerSec is generated tokens per second over DurationSec.
	OutputTokensPerSec float64 `json:"output_tokens_per_sec"`

	// TTFT is over all successful requests; TTFTAgent and TTFTOneShot
	// split it by request kind, because cache-aware routing should help
	// agent turns most and may cost one-shot requests something.
	TTFT        Latency `json:"ttft"`
	TTFTAgent   Latency `json:"ttft_agent"`
	TTFTOneShot Latency `json:"ttft_oneshot"`
	E2E         Latency `json:"e2e"`

	// CacheHitRate is cached prompt tokens / prompt tokens, as reported
	// by the backends, over successful requests.
	CacheHitRate float64 `json:"cache_hit_rate"`

	// MaxSendLagMs is the worst lateness of the generator itself. If it
	// is large relative to TTFT, the generator was overloaded and the
	// run should not be trusted.
	MaxSendLagMs float64 `json:"max_send_lag_ms"`
}

// Summarize aggregates results, skipping warmup ones.
func Summarize(label string, targetRate float64, results []Result) Summary {
	s := Summary{Label: label, TargetRate: targetRate}
	var (
		ttft, agent, oneShot, e2e []time.Duration
		prompt, cached, output    int
		first, last               time.Duration
		maxLag                    time.Duration
		seen                      bool
	)
	for _, r := range results {
		if r.Warmup {
			continue
		}
		s.Requests++
		if !seen || r.Scheduled < first {
			first = r.Scheduled
		}
		seen = true
		if end := r.Scheduled + r.E2E; end > last {
			last = end
		}
		maxLag = max(maxLag, r.SendLag)

		if !r.OK() {
			s.Errors++
			if r.Err == ErrDropped {
				s.Dropped++
			}
			continue
		}
		s.OK++
		ttft = append(ttft, r.TTFT)
		e2e = append(e2e, r.E2E)
		switch r.Kind {
		case trace.KindAgent:
			agent = append(agent, r.TTFT)
		case trace.KindOneShot:
			oneShot = append(oneShot, r.TTFT)
		}
		prompt += r.PromptTokens
		cached += r.CachedTokens
		output += r.OutputTokens
	}

	if dur := (last - first).Seconds(); dur > 0 {
		s.DurationSec = dur
		s.Throughput = float64(s.OK) / dur
		s.OutputTokensPerSec = float64(output) / dur
	}
	if prompt > 0 {
		s.CacheHitRate = float64(cached) / float64(prompt)
	}
	s.TTFT = latency(ttft)
	s.TTFTAgent = latency(agent)
	s.TTFTOneShot = latency(oneShot)
	s.E2E = latency(e2e)
	s.MaxSendLagMs = ms(maxLag)
	return s
}

// latency computes percentiles with the nearest-rank method: p99 is an
// actual observed value, with no interpolation.
func latency(ds []time.Duration) Latency {
	if len(ds) == 0 {
		return Latency{}
	}
	sorted := slices.Clone(ds)
	slices.Sort(sorted)
	var sum time.Duration
	for _, d := range sorted {
		sum += d
	}
	return Latency{
		Mean: ms(sum / time.Duration(len(sorted))),
		P50:  ms(percentile(sorted, 50)),
		P90:  ms(percentile(sorted, 90)),
		P99:  ms(percentile(sorted, 99)),
		Max:  ms(sorted[len(sorted)-1]),
	}
}

// percentile returns the nearest-rank p-th percentile of sorted values.
func percentile(sorted []time.Duration, p float64) time.Duration {
	rank := int(math.Ceil(p / 100 * float64(len(sorted))))
	return sorted[max(rank-1, 0)]
}

func ms(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}
