// Command preflight checks that a backend server can be benchmarked with
// a given trace, before spending GPU time on a run that would turn out
// broken or unfair.
//
//	preflight -backend http://gpu:8001 -trace trace.jsonl
//
// It sends a few of the trace's requests, one at a time, and reports:
//
//   - the server is up, serves the trace's model, and accepts the
//     requests (vLLM rejects tools unless tool_choice is set or tool
//     parsing is on);
//   - replies stream token counts and are exactly max_tokens long
//     (vLLM needs ignore_eos for that);
//   - repeated prompts are found in the cache, and the hit is visible
//     per request (cached_tokens) or at least in /metrics;
//   - tools are still part of the prompt (some vLLM versions drop them
//     with tool_choice "none");
//   - POST /reset_prefix_cache empties the cache (vLLM: needs
//     VLLM_SERVER_DEV_MODE=1).
//
// It also measures how many real tokens the trace's text becomes, per
// token the gateway estimates, and from that suggests the gateway's
// -index-blocks (its assumed cache size per backend). Exits 1 if any
// check fails; warnings don't fail it.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/loadgen"
	"github.com/artinSha/llm-kv-cache-router/internal/openai"
	"github.com/artinSha/llm-kv-cache-router/internal/prefix"
	"github.com/artinSha/llm-kv-cache-router/internal/tokenize"
	"github.com/artinSha/llm-kv-cache-router/internal/trace"
)

func main() {
	backend := flag.String("backend", "", "server URL, e.g. http://gpu:8001")
	tracePath := flag.String("trace", "", "trace file the benchmark will use")
	blockSize := flag.Int("block-size", prefix.DefaultBlockSize, "the gateway's -block-size")
	timeout := flag.Duration("timeout", 2*time.Minute, "per request")
	flag.Parse()
	if *backend == "" || *tracePath == "" {
		flag.Usage()
		os.Exit(2)
	}
	f, err := os.Open(*tracePath)
	if err != nil {
		fatal(err)
	}
	recs, err := trace.Read(f)
	f.Close()
	if err != nil {
		fatal(err)
	}

	c := &checker{url: strings.TrimRight(*backend, "/"), client: &http.Client{Timeout: *timeout}, out: os.Stdout}
	c.run(recs, *blockSize)
	if c.failed {
		os.Exit(1)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "preflight:", err)
	os.Exit(2)
}

type checker struct {
	url    string
	client *http.Client
	out    io.Writer
	failed bool
}

func (c *checker) ok(format string, a ...any)   { fmt.Fprintf(c.out, "ok    "+format+"\n", a...) }
func (c *checker) warn(format string, a ...any) { fmt.Fprintf(c.out, "WARN  "+format+"\n", a...) }
func (c *checker) info(format string, a ...any) { fmt.Fprintf(c.out, "      "+format+"\n", a...) }
func (c *checker) fail(format string, a ...any) {
	c.failed = true
	fmt.Fprintf(c.out, "FAIL  "+format+"\n", a...)
}

// run does the checks in order, stopping at the first failure that makes
// the rest meaningless.
func (c *checker) run(recs []trace.Record, blockSize int) {
	rec, req, ok := firstWithTools(recs)
	if !ok {
		c.fail("the trace has no request with tools to test with")
		return
	}
	if code, err := c.status(http.MethodGet, "/health"); err != nil || code != http.StatusOK {
		c.fail("GET /health: %v (status %d)", err, code)
		return
	}
	c.ok("server is up")
	maxModelLen := c.checkModel(req.Model)
	if !c.reset() {
		return
	}
	first, ok := c.checkAccepted(rec, req)
	if !ok || !c.checkCacheHit(rec) {
		return
	}
	c.checkTools(rec, first)
	if !c.checkReset(rec) {
		return
	}
	c.sizes(recs, first, req, maxModelLen, blockSize, c.counters())
}

// checkAccepted: the trace's request is accepted, and the reply has token
// counts and the length the trace asks for.
func (c *checker) checkAccepted(rec trace.Record, req *openai.ChatCompletionRequest) (loadgen.Result, bool) {
	r := c.send(rec)
	if !r.OK() {
		c.fail("trace request refused: %s", r.Err)
		if strings.Contains(r.Err, "tool") {
			c.info("regenerate the trace with tracegen -tool-choice none, or start vLLM with tool parsing on")
		}
		return r, false
	}
	if r.PromptTokens == 0 {
		c.fail("no token counts in the stream (stream_options.include_usage ignored?)")
		return r, false
	}
	c.ok("trace request accepted: %d prompt tokens, first token after %v", r.PromptTokens, r.TTFT.Round(time.Millisecond))
	if want := req.OutputLimit(); r.OutputTokens != want {
		c.warn("reply was %d tokens, the trace asks for %d: replies will vary in length (regenerate the trace with tracegen -ignore-eos)", r.OutputTokens, want)
	} else {
		c.ok("reply is exactly max_tokens (%d) long", want)
	}
	return r, true
}

// checkCacheHit: sent again, the prompt is found in the cache, and the
// hit is visible per request or at least in /metrics.
func (c *checker) checkCacheHit(rec trace.Record) bool {
	r, hits := c.sendCounted(rec)
	switch {
	case !r.OK():
		c.fail("repeated request failed: %s", r.Err)
		return false
	case r.CachedReported && r.CachedTokens > 0:
		c.ok("repeat found %d of %d prompt tokens in the cache (per-request cached_tokens works)", r.CachedTokens, r.PromptTokens)
		return true
	case r.CachedReported:
		c.fail("the repeated prompt was not found in the cache (is prefix caching on?)")
		return false
	case hits > 0:
		c.warn("no per-request cached_tokens; the hit rate will come from /metrics (backend_cache_hit_rate_with_warmup)")
		c.ok("repeat found %.0f prompt tokens in the cache (from /metrics)", hits)
		return true
	case hits < 0:
		c.fail("no cache hit visible: no cached_tokens in replies and no vllm:prefix_cache_* counters in /metrics")
		return false
	default:
		c.fail("the repeated prompt was not found in the cache (is prefix caching on?)")
		return false
	}
}

// checkTools: the tools are part of the prompt (some vLLM versions drop
// them with tool_choice "none"). Only warns: the benchmark still works.
func (c *checker) checkTools(rec trace.Record, withTools loadgen.Result) {
	bare, err := withoutTools(rec)
	if err != nil {
		return
	}
	r := c.send(bare)
	switch {
	case !r.OK():
		c.warn("request without tools failed (%s); couldn't check that tools are in the prompt", r.Err)
	case r.PromptTokens < withTools.PromptTokens:
		c.ok("tools are in the prompt (%d of its tokens)", withTools.PromptTokens-r.PromptTokens)
	default:
		c.warn("tools don't change the prompt size: the server seems to drop them (vLLM: check --exclude-tools-when-tool-choice-none)")
	}
}

// checkReset: after POST /reset_prefix_cache the prompt isn't cached any
// more, so every benchmark run can start cold. Any hit at all fails.
func (c *checker) checkReset(rec trace.Record) bool {
	if !c.reset() {
		return false
	}
	r, hits := c.sendCounted(rec)
	switch {
	case !r.OK():
		c.fail("request after reset failed: %s", r.Err)
		return false
	case r.CachedTokens > 0 || hits > 0:
		c.fail("after POST /reset_prefix_cache the prompt was still cached")
		return false
	default:
		c.ok("POST /reset_prefix_cache empties the cache")
		return true
	}
}

// sizes reports the real-to-estimated token ratio and what it means for
// the trace's longest prompt and the gateway's index size.
func (c *checker) sizes(recs []trace.Record, first loadgen.Result, req *openai.ChatCompletionRequest, maxModelLen int, blockSize int, m *counters) {
	est := tokenize.Count(openai.RenderChat(req))
	ratio := float64(first.PromptTokens) / float64(est)
	c.info("")
	c.info("the server counts %d tokens where the gateway estimates %d: %.2f real tokens per estimated token", first.PromptTokens, est, ratio)

	longest := 0
	for _, r := range recs {
		var q openai.ChatCompletionRequest
		if json.Unmarshal(r.Body, &q) == nil {
			longest = max(longest, tokenize.Count(openai.RenderChat(&q))+q.OutputLimit())
		}
	}
	need := int(math.Ceil(float64(longest) * ratio))
	switch {
	case maxModelLen == 0:
		c.info("longest request needs about %d tokens of context (prompt + reply)", need)
	case need > maxModelLen:
		c.fail("longest request needs about %d tokens of context; the server allows %d (start it with a larger --max-model-len, or use a smaller trace)", need, maxModelLen)
	default:
		c.ok("longest request needs about %d tokens of context; the server allows %d", need, maxModelLen)
	}

	if m != nil && m.cacheTokens > 0 {
		blocks := int(float64(m.cacheTokens) / ratio / float64(blockSize))
		c.info("the server's KV cache holds %d tokens: suggest gateway -index-blocks %d", m.cacheTokens, blocks)
	} else {
		c.info("cache size unknown: vLLM logs it at startup (\"GPU KV cache size: N tokens\");")
		c.info("set gateway -index-blocks to N / %.2f / %d", ratio, blockSize)
	}
}

func firstWithTools(recs []trace.Record) (trace.Record, *openai.ChatCompletionRequest, bool) {
	for _, r := range recs {
		var q openai.ChatCompletionRequest
		if json.Unmarshal(r.Body, &q) == nil && q.Tools != nil {
			return r, &q, true
		}
	}
	return trace.Record{}, nil, false
}

// withoutTools returns rec with tools and tool_choice removed.
func withoutTools(rec trace.Record) (trace.Record, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body, &body); err != nil {
		return rec, err
	}
	delete(body, "tools")
	delete(body, "tool_choice")
	b, err := json.Marshal(body)
	rec.Body = b
	return rec, err
}

func (c *checker) send(rec trace.Record) loadgen.Result {
	return loadgen.Send(context.Background(), c.client, c.url, rec)
}

// sendCounted sends rec and also returns how many cache hits the server's
// /metrics counted meanwhile, or -1 if it has no such counters.
func (c *checker) sendCounted(rec trace.Record) (loadgen.Result, float64) {
	before := c.counters()
	r := c.send(rec)
	after := c.counters()
	if before == nil || after == nil {
		return r, -1
	}
	return r, after.hits - before.hits
}

func (c *checker) status(method, path string) (int, error) {
	req, _ := http.NewRequest(method, c.url+path, nil)
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, err
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode, nil
}

func (c *checker) reset() bool {
	code, err := c.status(http.MethodPost, "/reset_prefix_cache")
	if err != nil || code != http.StatusOK {
		c.fail("POST /reset_prefix_cache: %v (status %d); vLLM serves it only with VLLM_SERVER_DEV_MODE=1", err, code)
		return false
	}
	return true
}

// checkModel checks the trace's model is served, and returns the server's
// context limit (vLLM lists max_model_len), or 0 if unknown.
func (c *checker) checkModel(model string) int {
	resp, err := c.client.Get(c.url + "/v1/models")
	if err != nil {
		c.warn("GET /v1/models: %v; model name not checked", err)
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		c.info("GET /v1/models: status %d; model name not checked", resp.StatusCode)
		return 0
	}
	var list struct {
		Data []struct {
			ID          string `json:"id"`
			MaxModelLen int    `json:"max_model_len"`
		} `json:"data"`
	}
	json.NewDecoder(resp.Body).Decode(&list)
	var ids []string
	for _, m := range list.Data {
		if m.ID == model {
			c.ok("server serves the trace's model %q", model)
			return m.MaxModelLen
		}
		ids = append(ids, m.ID)
	}
	c.fail("the trace asks for model %q; the server has %v (tracegen -model, or vllm serve --served-model-name)", model, ids)
	return 0
}

// counters are the server's prefix-cache counters from /metrics.
type counters struct {
	queries, hits float64
	cacheTokens   int // KV cache size, if the server says (vLLM's cache_config_info)
}

var labelRe = regexp.MustCompile(`(\w+)="([^"]*)"`)

// counters reads /metrics; nil if it has no prefix-cache counters.
func (c *checker) counters() *counters {
	resp, err := c.client.Get(c.url + "/metrics")
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var m counters
	found := false
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "#") {
			continue
		}
		name, rest, _ := strings.Cut(line, " ")
		labels := ""
		if i := strings.IndexByte(line, '{'); i >= 0 {
			j := strings.LastIndexByte(line, '}')
			name, labels, rest = line[:i], line[i+1:j], strings.TrimSpace(line[j+1:])
		}
		v, _ := strconv.ParseFloat(strings.Fields(rest + " 0")[0], 64)
		switch strings.TrimSuffix(name, "_total") {
		case "vllm:prefix_cache_queries":
			m.queries += v
			found = true
		case "vllm:prefix_cache_hits":
			m.hits += v
		case "vllm:cache_config_info":
			l := map[string]string{}
			for _, kv := range labelRe.FindAllStringSubmatch(labels, -1) {
				l[kv[1]] = kv[2]
			}
			blocks, _ := strconv.Atoi(l["num_gpu_blocks"])
			size, _ := strconv.Atoi(l["block_size"])
			m.cacheTokens = blocks * size
		}
	}
	if !found {
		return nil
	}
	return &m
}
