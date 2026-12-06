package loadgen

import (
	"math"
	"testing"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/trace"
)

func TestPercentileNearestRank(t *testing.T) {
	var ds []time.Duration
	for i := 1; i <= 100; i++ {
		ds = append(ds, time.Duration(i)*time.Millisecond)
	}
	for p, want := range map[float64]time.Duration{50: 50, 90: 90, 99: 99, 100: 100, 1: 1} {
		if got := percentile(ds, p); got != want*time.Millisecond {
			t.Errorf("p%.0f = %v, want %vms", p, got, want)
		}
	}
	if got := percentile([]time.Duration{7}, 99); got != 7 {
		t.Errorf("single value p99 = %v", got)
	}
}

func TestSummarize(t *testing.T) {
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	results := []Result{
		// Warmup: ignored entirely, even though it is slow.
		{Warmup: true, Kind: trace.KindAgent, TTFT: ms(9000), E2E: ms(9000), PromptTokens: 1000},
		{Kind: trace.KindAgent, Scheduled: ms(0), TTFT: ms(10), E2E: ms(100),
			PromptTokens: 100, CachedTokens: 80, OutputTokens: 10},
		{Kind: trace.KindOneShot, Scheduled: ms(500), TTFT: ms(30), E2E: ms(200),
			PromptTokens: 100, CachedTokens: 0, OutputTokens: 10, SendLag: ms(2)},
		{Kind: trace.KindAgent, Scheduled: ms(600), E2E: ms(5), Err: "status 500"},
		{Kind: trace.KindAgent, Scheduled: ms(700), Err: ErrDropped},
	}
	s := Summarize("roundrobin", 10, results)

	if s.Requests != 4 || s.OK != 2 || s.Errors != 2 || s.Dropped != 1 {
		t.Errorf("counts: %+v", s)
	}
	// From scheduled 0 to the last completion at 700ms.
	if math.Abs(s.DurationSec-0.7) > 1e-9 {
		t.Errorf("duration %v, want 0.7", s.DurationSec)
	}
	if math.Abs(s.Throughput-2/0.7) > 1e-9 || math.Abs(s.OutputTokensPerSec-20/0.7) > 1e-9 {
		t.Errorf("throughput %v rps, %v tok/s", s.Throughput, s.OutputTokensPerSec)
	}
	if s.CacheHitRate != 0.4 {
		t.Errorf("cache hit rate %v, want 0.4", s.CacheHitRate)
	}
	if s.TTFTAgent.P50 != 10 || s.TTFTOneShot.P50 != 30 || s.TTFT.Max != 30 || s.TTFT.Mean != 20 {
		t.Errorf("ttft: all %+v agent %+v oneshot %+v", s.TTFT, s.TTFTAgent, s.TTFTOneShot)
	}
	if s.MaxSendLagMs != 2 {
		t.Errorf("max send lag %v", s.MaxSendLagMs)
	}
}

func TestSummarizeEmpty(t *testing.T) {
	s := Summarize("x", 1, nil)
	if s.Requests != 0 || s.Throughput != 0 || s.TTFT.P99 != 0 {
		t.Fatalf("got %+v", s)
	}
}
