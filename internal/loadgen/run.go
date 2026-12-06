package loadgen

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/trace"
)

// Config describes one load-generation run.
type Config struct {
	BaseURL string         // where to send, e.g. http://localhost:8000
	Records []trace.Record // sent in order
	Rate    float64        // average requests per second
	Seed    uint64         // fixes the send times
	Warmup  int            // first N requests are sent but left out of summaries
	// MaxInFlight protects the machine running the generator. A request
	// due while this many are unfinished is skipped and counted as an
	// error, not delayed, since delaying would hide the system's slowness.
	MaxInFlight    int
	RequestTimeout time.Duration // per request (default 5 minutes)
}

// ErrDropped is the error recorded for a request skipped at MaxInFlight.
const ErrDropped = "dropped: load generator at max in-flight"

// Run sends cfg.Records at their planned times and returns one Result per
// request sent, in trace order. Cancelling ctx stops the run.
func Run(ctx context.Context, cfg Config) []Result {
	if cfg.MaxInFlight <= 0 {
		cfg.MaxInFlight = 4096
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 5 * time.Minute
	}
	client := &http.Client{Transport: newTransport(cfg.MaxInFlight)}

	arrivals := PoissonArrivals(len(cfg.Records), cfg.Rate, cfg.Seed)
	results := make([]Result, len(cfg.Records))
	var (
		wg       sync.WaitGroup
		inFlight atomic.Int64
	)

	start := time.Now()
	sent := 0
	for i, rec := range cfg.Records {
		scheduled := start.Add(arrivals[i])
		if !sleepUntil(ctx, scheduled) {
			break // cancelled: stop sending
		}
		sent++
		if inFlight.Load() >= int64(cfg.MaxInFlight) {
			results[i] = newResult(rec, arrivals[i])
			results[i].Warmup = i < cfg.Warmup
			results[i].Err = ErrDropped
			continue
		}

		inFlight.Add(1)
		wg.Go(func() {
			defer inFlight.Add(-1)
			reqCtx, cancel := context.WithTimeout(ctx, cfg.RequestTimeout)
			defer cancel()
			// Each goroutine writes only its own entry, so no lock is needed.
			results[i] = sendOne(reqCtx, client, cfg.BaseURL, rec, start, scheduled)
			results[i].Warmup = i < cfg.Warmup
		})
	}
	wg.Wait()
	return results[:sent]
}

// newTransport allows one connection per unfinished request, so requests
// never wait inside the generator.
func newTransport(maxConns int) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConns = maxConns
	t.MaxIdleConnsPerHost = maxConns
	t.MaxConnsPerHost = 0 // unlimited
	return t
}

// sleepUntil waits until t. It returns false if ctx ended first.
func sleepUntil(ctx context.Context, t time.Time) bool {
	d := time.Until(t)
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
