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
	// BaseURL is the gateway (or a single backend), e.g. http://localhost:8000.
	BaseURL string
	// Records are replayed in order; record i is sent at arrival i.
	Records []trace.Record
	// Rate is the mean request rate in requests/second.
	Rate float64
	// Seed fixes the arrival schedule.
	Seed uint64
	// Warmup is the number of leading requests sent but marked as warmup,
	// so they can be left out of summaries. They fill caches from cold
	// and let connections get established.
	Warmup int
	// MaxInFlight caps outstanding requests. When it's reached, a
	// scheduled request is dropped (recorded as an error) rather than
	// delayed, because delaying would turn this into a closed-loop test.
	// It exists only to protect the machine running the generator.
	MaxInFlight int
	// RequestTimeout bounds each request. Defaults to 5 minutes.
	RequestTimeout time.Duration
}

// ErrDropped is the Result.Err of a request dropped at MaxInFlight.
const ErrDropped = "dropped: load generator at max in-flight"

// Run replays cfg.Records at their scheduled times and returns one Result
// per record, in trace order. Cancelling ctx stops new sends and cancels
// outstanding requests.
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
	for i, rec := range cfg.Records {
		scheduled := start.Add(arrivals[i])
		if !sleepUntil(ctx, scheduled) {
			break
		}
		if inFlight.Load() >= int64(cfg.MaxInFlight) {
			results[i] = Result{Index: rec.Index, Kind: rec.Kind, Session: rec.Session,
				Turn: rec.Turn, Scheduled: arrivals[i], Err: ErrDropped}
			results[i].Warmup = i < cfg.Warmup
			continue
		}

		inFlight.Add(1)
		wg.Go(func() {
			defer inFlight.Add(-1)
			reqCtx, cancel := context.WithTimeout(ctx, cfg.RequestTimeout)
			defer cancel()
			// Each goroutine writes only its own slot: no lock needed.
			results[i] = sendOne(reqCtx, client, cfg.BaseURL, rec, start, scheduled)
			results[i].Warmup = i < cfg.Warmup
		})
	}
	wg.Wait()

	// If ctx was cancelled mid-run, drop the records never sent.
	sent := results[:0]
	for _, r := range results {
		if r.Kind != "" {
			sent = append(sent, r)
		}
	}
	return sent
}

// newTransport allows as many connections as requests in flight, so the
// generator never queues requests on its own side.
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
