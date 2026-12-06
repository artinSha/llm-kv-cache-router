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

// Summary sums up one run, leaving out warmup requests.
type Summary struct {
	// Label names the run, usually after the routing policy.
	Label string `json:"label"`
	// TargetRate is the requested rate (requests per second).
	TargetRate float64 `json:"target_rate"`

	Requests int `json:"requests"` // measured requests
	OK       int `json:"ok"`
	Errors   int `json:"errors"`  // includes Dropped
	Dropped  int `json:"dropped"` // skipped by the generator (see Config.MaxInFlight)

	// DurationSec runs from the first measured request's planned send to
	// the last one's completion.
	DurationSec float64 `json:"duration_sec"`
	// Throughput is successful requests per second.
	Throughput float64 `json:"throughput_rps"`
	// OutputTokensPerSec is generated tokens per second.
	OutputTokensPerSec float64 `json:"output_tokens_per_sec"`

	// Time to first token, overall and split by request kind: a routing
	// policy can help conversation turns while hurting single questions.
	TTFT        Latency `json:"ttft"`
	TTFTAgent   Latency `json:"ttft_agent"`
	TTFTOneShot Latency `json:"ttft_oneshot"`
	E2E         Latency `json:"e2e"`

	// CacheHitRate is the share of prompt tokens the backends reported as
	// found in their cache.
	CacheHitRate float64 `json:"cache_hit_rate"`

	// MaxSendLagMs is how late the generator was at worst. If it's large
	// compared with TTFT, the generator couldn't keep up; distrust the run.
	MaxSendLagMs float64 `json:"max_send_lag_ms"`
}

// Summarize sums up results, skipping warmup ones.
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

// latency computes percentiles. Each reported value is one that was
// actually measured (no averaging between neighbours).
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

// percentile returns the p-th percentile of sorted values: the smallest
// value with at least p% of values at or below it.
func percentile(sorted []time.Duration, p float64) time.Duration {
	rank := int(math.Ceil(p / 100 * float64(len(sorted))))
	return sorted[max(rank-1, 0)]
}

func ms(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}
