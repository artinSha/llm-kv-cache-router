// Command loadgen replays a trace against the gateway, sending requests at
// random times averaging -rate per second, and reports latency, throughput
// and cache hit rate (see package loadgen).
//
//	go run ./cmd/loadgen -url http://localhost:8000 -trace traces/agent.jsonl \
//	    -rate 20 -label roundrobin -out bench/results/rr-20
//
// writes bench/results/rr-20.csv (raw, one row per request) and
// bench/results/rr-20.summary.json, and prints the summary.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/loadgen"
	"github.com/artinSha/llm-kv-cache-router/internal/trace"
)

func main() {
	url := flag.String("url", "http://localhost:8000", "gateway base URL")
	tracePath := flag.String("trace", "", "trace file (JSON Lines) to replay")
	rate := flag.Float64("rate", 10, "mean request rate, requests/second")
	seed := flag.Uint64("seed", 1, "seed for the arrival schedule")
	n := flag.Int("n", 0, "replay only the first n records (0 = all)")
	warmup := flag.Int("warmup", 0, "leading requests to send but exclude from the summary")
	label := flag.String("label", "", "run label, e.g. the routing policy")
	out := flag.String("out", "", "output path prefix for .csv and .summary.json (none if empty)")
	maxInFlight := flag.Int("max-inflight", 4096, "drop scheduled requests beyond this many outstanding")
	flag.Parse()

	fail := func(err error) {
		fmt.Fprintln(os.Stderr, "loadgen:", err)
		os.Exit(1)
	}
	if *tracePath == "" {
		fail(fmt.Errorf("-trace is required"))
	}
	f, err := os.Open(*tracePath)
	if err != nil {
		fail(err)
	}
	records, err := trace.Read(f)
	f.Close()
	if err != nil {
		fail(err)
	}
	if *n > 0 && *n < len(records) {
		records = records[:*n]
	}
	if *warmup >= len(records) {
		fail(fmt.Errorf("-warmup %d leaves no measured requests out of %d", *warmup, len(records)))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Fprintf(os.Stderr, "replaying %d requests at %.2f req/s (~%s) against %s\n",
		len(records), *rate, (time.Duration(float64(len(records)) / *rate * float64(time.Second))).Round(time.Second), *url)
	results := loadgen.Run(ctx, loadgen.Config{
		BaseURL:     *url,
		Records:     records,
		Rate:        *rate,
		Seed:        *seed,
		Warmup:      *warmup,
		MaxInFlight: *maxInFlight,
	})
	summary := loadgen.Summarize(*label, *rate, results)

	if *out != "" {
		if err := writeOutputs(*out, results, summary); err != nil {
			fail(err)
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.Encode(summary)
	if ctx.Err() != nil {
		fmt.Fprintln(os.Stderr, "loadgen: interrupted; results are partial")
		os.Exit(130)
	}
}

func writeOutputs(prefix string, results []loadgen.Result, summary loadgen.Summary) error {
	if err := os.MkdirAll(filepath.Dir(prefix), 0o755); err != nil {
		return err
	}
	csvFile, err := os.Create(prefix + ".csv")
	if err != nil {
		return err
	}
	if err := loadgen.WriteCSV(csvFile, results); err != nil {
		csvFile.Close()
		return err
	}
	if err := csvFile.Close(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(prefix+".summary.json", append(b, '\n'), 0o644)
}
