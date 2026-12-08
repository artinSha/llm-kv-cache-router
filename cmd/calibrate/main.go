// Command calibrate measures a server's speed in the terms of the fake
// backend's cost model, so the model can be checked against reality and
// its settings fitted:
//
//	time to first token = PrefillPerToken × uncached prompt tokens
//	time per output token = DecodePerToken
//
//	calibrate -backend http://gpu:8001 -model qwen -out bench/results/<date>-calibrate
//
// It runs two experiments:
//
//  1. Prefill, one request at a time. Prompts of several sizes, each made
//     of fresh random text so nothing is cached, then each sent again so
//     it is. A straight line fitted to cold TTFT against prompt size gives
//     the cost per prompt token (slope) and a fixed cost per request
//     (intercept), which the fake backend doesn't model.
//  2. Decode, at several concurrencies: k requests with short prompts and
//     long replies at once. The fake backend assumes each output token
//     takes the same time however many requests run together; a real
//     server batches them, so this shows how far that holds.
//
// Prompt sizes are counted in the gateway's estimated tokens (package
// tokenize), the unit the fake backend uses; the server's own counts are
// recorded too. Every measurement is written to <out>/calibrate.csv and
// the fitted numbers to <out>/summary.json.
package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/loadgen"
	"github.com/artinSha/llm-kv-cache-router/internal/openai"
	"github.com/artinSha/llm-kv-cache-router/internal/tokenize"
	"github.com/artinSha/llm-kv-cache-router/internal/trace"
)

// config is a calibration run's settings, from the flags.
type config struct {
	backend, model string
	sizes          []int // prompt sizes for the prefill experiment, in estimated tokens
	repeats        int   // requests per size
	concurrency    []int // request counts for the decode experiment
	decodeTokens   int   // reply length in the decode experiment
	ignoreEOS      bool
	seed           uint64
	timeout        time.Duration
	progress       io.Writer // where to report what's being measured
}

// decodePromptSize is the prompt size in the decode experiment: short, so
// prefill hardly delays the output being measured.
const decodePromptSize = 100

// sample is one measured request (one CSV row).
type sample struct {
	Experiment   string // "prefill-cold", "prefill-warm" or "decode"
	Size         int    // prompt size, estimated tokens
	Concurrency  int
	PromptTokens int // as the server counted them
	CachedTokens int
	OutputTokens int
	TTFT, E2E    time.Duration
	Err          string
}

func main() {
	cfg := config{progress: os.Stderr}
	out := flag.String("out", "", "output directory")
	flag.StringVar(&cfg.backend, "backend", "", "server URL")
	flag.StringVar(&cfg.model, "model", "fake-model", "model name to request")
	sizes := flag.String("sizes", "250,500,1000,2000,4000,8000", "prompt sizes for the prefill experiment, in estimated tokens")
	flag.IntVar(&cfg.repeats, "repeats", 5, "requests per prompt size")
	conc := flag.String("concurrency", "1,4,8,16,32", "requests at once in the decode experiment")
	flag.IntVar(&cfg.decodeTokens, "decode-tokens", 256, "reply length in the decode experiment")
	flag.BoolVar(&cfg.ignoreEOS, "ignore-eos", true, "ask for exactly max_tokens tokens (vLLM's ignore_eos)")
	flag.Uint64Var(&cfg.seed, "seed", 1, "random seed for prompt text")
	flag.DurationVar(&cfg.timeout, "timeout", 5*time.Minute, "per request")
	flag.Parse()
	var err error
	if cfg.sizes, err = ints(*sizes); err == nil {
		cfg.concurrency, err = ints(*conc)
	}
	if err != nil || cfg.backend == "" || *out == "" {
		flag.Usage()
		os.Exit(2)
	}

	samples := measure(cfg)
	s := summarize(samples, cfg)
	if err := write(*out, samples, s); err != nil {
		fmt.Fprintln(os.Stderr, "calibrate:", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	fmt.Println(string(b))
}

func ints(s string) ([]int, error) {
	var out []int
	for _, f := range strings.Split(s, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || n < 1 {
			return nil, fmt.Errorf("bad number %q", f)
		}
		out = append(out, n)
	}
	return out, nil
}

// measure runs both experiments and returns every sample.
func measure(cfg config) []sample {
	client := &http.Client{Timeout: cfg.timeout}
	rng := rand.New(rand.NewPCG(cfg.seed, 0xca1))
	send := func(rec trace.Record, size, conc int, experiment string) sample {
		r := loadgen.Send(context.Background(), client, strings.TrimRight(cfg.backend, "/"), rec)
		return sample{Experiment: experiment, Size: size, Concurrency: conc, PromptTokens: r.PromptTokens,
			CachedTokens: r.CachedTokens, OutputTokens: r.OutputTokens, TTFT: r.TTFT, E2E: r.E2E, Err: r.Err}
	}

	var out []sample
	// A first request so one-time startup costs don't land in a sample.
	first, _ := cfg.request(rng, 50, 4)
	send(first, 0, 1, "")

	for _, size := range cfg.sizes {
		fmt.Fprintf(cfg.progress, "prefill: %d tokens x %d\n", size, cfg.repeats)
		for range cfg.repeats {
			rec, n := cfg.request(rng, size, 1)
			out = append(out, send(rec, n, 1, "prefill-cold"), send(rec, n, 1, "prefill-warm"))
		}
	}

	for _, k := range cfg.concurrency {
		fmt.Fprintf(cfg.progress, "decode: %d at once\n", k)
		for range 2 {
			recs, sizes := make([]trace.Record, k), make([]int, k)
			for i := range recs {
				recs[i], sizes[i] = cfg.request(rng, decodePromptSize, cfg.decodeTokens)
			}
			res := make([]sample, k)
			var wg sync.WaitGroup
			for i, rec := range recs {
				wg.Go(func() { res[i] = send(rec, sizes[i], k, "decode") })
			}
			wg.Wait()
			out = append(out, res...)
		}
	}
	return out
}

// request builds a streamed chat request whose prompt is about size
// estimated tokens of fresh random text (so nothing is cached), asking for
// maxTokens. It returns the prompt's actual size in estimated tokens.
func (cfg config) request(rng *rand.Rand, size, maxTokens int) (trace.Record, int) {
	const letters = "abcdefghijklmnopqrstuvwxyz"
	req := openai.ChatCompletionRequest{
		Model: cfg.model, MaxTokens: &maxTokens, Stream: true,
		StreamOptions: &openai.StreamOptions{IncludeUsage: true}, IgnoreEOS: cfg.ignoreEOS,
		Messages: []openai.ChatMessage{{Role: "user"}},
	}
	// Words of 1-4 letters are one estimated token each, so after the
	// chat format's own tokens, add one word per token still needed.
	var b strings.Builder
	for range size - tokenize.Count(openai.RenderChat(&req)) {
		for range 1 + rng.IntN(4) {
			b.WriteByte(letters[rng.IntN(len(letters))])
		}
		b.WriteByte(' ')
	}
	req.Messages[0].Content = openai.MessageContent(b.String())
	body, _ := json.Marshal(req)
	return trace.Record{Path: "/v1/chat/completions", Body: body}, tokenize.Count(openai.RenderChat(&req))
}

// summary is the fitted model, from the samples.
type summary struct {
	Prefill struct {
		// TTFT ≈ FixedMs + PerTokenUs × size, fitted to cold requests.
		FixedMs    float64 `json:"fixed_ms"`
		PerTokenUs float64 `json:"per_estimated_token_us"`
		// Real tokens (the server's count) per estimated token.
		RealTokensPerEstimated float64 `json:"real_tokens_per_estimated"`
		// Median TTFT by size, cold and with the prompt cached.
		ColdMs map[int]float64 `json:"cold_ttft_median_ms"`
		WarmMs map[int]float64 `json:"warm_ttft_median_ms"`
	} `json:"prefill"`
	// Median time per output token by number of requests at once.
	DecodeMsPerToken map[int]float64 `json:"decode_ms_per_token_median"`
	Errors           int             `json:"errors"`
	// Fake backend flags that match the measured costs at concurrency 1.
	FakeBackendFlags string `json:"fakebackend_flags"`
}

func summarize(samples []sample, cfg config) summary {
	var s summary
	s.Prefill.ColdMs, s.Prefill.WarmMs, s.DecodeMsPerToken = map[int]float64{}, map[int]float64{}, map[int]float64{}
	ms := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

	var xs, ys []float64
	var real, est float64
	cold, warm, decode := map[int][]float64{}, map[int][]float64{}, map[int][]float64{}
	for _, x := range samples {
		if x.Err != "" {
			s.Errors++
			continue
		}
		switch x.Experiment {
		case "prefill-cold":
			xs, ys = append(xs, float64(x.Size)), append(ys, ms(x.TTFT))
			cold[x.Size] = append(cold[x.Size], ms(x.TTFT))
			real, est = real+float64(x.PromptTokens), est+float64(x.Size)
		case "prefill-warm":
			warm[x.Size] = append(warm[x.Size], ms(x.TTFT))
		case "decode":
			if x.OutputTokens > 1 {
				decode[x.Concurrency] = append(decode[x.Concurrency], ms(x.E2E-x.TTFT)/float64(x.OutputTokens-1))
			}
		}
	}
	for k, v := range cold {
		s.Prefill.ColdMs[k] = round(median(v), 2)
	}
	for k, v := range warm {
		s.Prefill.WarmMs[k] = round(median(v), 2)
	}
	for k, v := range decode {
		s.DecodeMsPerToken[k] = round(median(v), 3)
	}
	a, b := fitLine(xs, ys)
	s.Prefill.FixedMs, s.Prefill.PerTokenUs = round(a, 2), round(b*1000, 2)
	if est > 0 {
		s.Prefill.RealTokensPerEstimated = round(real/est, 3)
	}
	if d, ok := s.DecodeMsPerToken[slices.Min(cfg.concurrency)]; ok {
		s.FakeBackendFlags = fmt.Sprintf("-prefill-per-token %dus -decode-per-token %dus",
			int(b*1000+0.5), int(d*1000+0.5))
	}
	return s
}

// fitLine returns the least-squares line y = a + b·x.
func fitLine(xs, ys []float64) (a, b float64) {
	n := float64(len(xs))
	if n < 2 {
		return 0, 0
	}
	var sx, sy, sxx, sxy float64
	for i := range xs {
		sx, sy, sxx, sxy = sx+xs[i], sy+ys[i], sxx+xs[i]*xs[i], sxy+xs[i]*ys[i]
	}
	den := n*sxx - sx*sx
	if den == 0 {
		return sy / n, 0
	}
	b = (n*sxy - sx*sy) / den
	return (sy - b*sx) / n, b
}

func median(v []float64) float64 {
	v = slices.Clone(v)
	slices.Sort(v)
	if len(v)%2 == 1 {
		return v[len(v)/2]
	}
	return (v[len(v)/2-1] + v[len(v)/2]) / 2
}

func round(x float64, digits int) float64 {
	p := math.Pow(10, float64(digits))
	return math.Round(x*p) / p
}

func write(dir string, samples []sample, s summary) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(dir, "calibrate.csv"))
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	w.Write([]string{"experiment", "size_estimated_tokens", "concurrency", "prompt_tokens", "cached_tokens",
		"output_tokens", "ttft_ms", "e2e_ms", "error"})
	for _, x := range samples {
		w.Write([]string{x.Experiment, strconv.Itoa(x.Size), strconv.Itoa(x.Concurrency), strconv.Itoa(x.PromptTokens),
			strconv.Itoa(x.CachedTokens), strconv.Itoa(x.OutputTokens),
			strconv.FormatFloat(float64(x.TTFT)/1e6, 'f', 3, 64), strconv.FormatFloat(float64(x.E2E)/1e6, 'f', 3, 64), x.Err})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(filepath.Join(dir, "summary.json"), append(b, '\n'), 0o644)
}
