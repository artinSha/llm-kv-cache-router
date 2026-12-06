package loadgen

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
	"github.com/artinSha/llm-kv-cache-router/internal/trace"
)

// BackendHeader is the response header naming the backend that served a
// request (set by the gateway).
const BackendHeader = "X-Routed-To"

// Result is the outcome of one request, as the client saw it.
//
// Latencies are measured from the request's *scheduled* send time, not
// from when it was actually sent. If the load generator itself falls
// behind, that delay counts against the system instead of silently
// vanishing (avoiding "coordinated omission"). SendLag records how late
// the send was, so a run where the generator was the bottleneck can be
// spotted and thrown out.
type Result struct {
	Index   int
	Kind    string
	Session string
	Turn    int
	// Warmup results are sent but left out of summaries.
	Warmup bool

	Backend string
	Status  int

	Scheduled time.Duration // offset of the scheduled send from run start
	SendLag   time.Duration // actual send time minus scheduled send time
	TTFT      time.Duration // scheduled send -> first output token
	E2E       time.Duration // scheduled send -> response complete

	PromptTokens int
	CachedTokens int
	OutputTokens int

	// Err is empty on success.
	Err string
}

// newResult starts a Result with the record's labels filled in.
func newResult(rec trace.Record, scheduled time.Duration) Result {
	return Result{Index: rec.Index, Kind: rec.Kind, Session: rec.Session, Turn: rec.Turn, Scheduled: scheduled}
}

// OK reports whether the request completed successfully.
func (r *Result) OK() bool { return r.Err == "" }

// sendOne sends rec to baseURL and measures it. scheduled is when the
// request was meant to be sent; the call should happen at or just after it.
func sendOne(ctx context.Context, client *http.Client, baseURL string, rec trace.Record, start, scheduled time.Time) Result {
	res := newResult(rec, scheduled.Sub(start))
	res.SendLag = time.Since(scheduled)
	fail := func(format string, args ...any) Result {
		res.Err = fmt.Sprintf(format, args...)
		res.E2E = time.Since(scheduled)
		return res
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+rec.Path, bytes.NewReader(rec.Body))
	if err != nil {
		return fail("building request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return fail("sending: %v", err)
	}
	defer resp.Body.Close()
	res.Status = resp.StatusCode
	res.Backend = resp.Header.Get(BackendHeader)

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fail("status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		err = readStream(resp.Body, scheduled, &res)
	} else {
		err = readJSON(resp.Body, scheduled, &res)
	}
	res.E2E = time.Since(scheduled)
	if err != nil {
		res.Err = err.Error()
	}
	return res
}

// chunk covers both chat and completions streaming chunks, plus the error
// event the gateway sends if a backend fails mid-stream.
type chunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
		Text string `json:"text"`
	} `json:"choices"`
	Usage *openai.Usage       `json:"usage"`
	Error *openai.ErrorDetail `json:"error"`
}

// readStream consumes an SSE response, recording TTFT at the first event
// that carries output text, and token counts from the usage chunk.
func readStream(body io.Reader, scheduled time.Time, res *Result) error {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	contentEvents := 0
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue // blank separator lines, comments
		}
		if data == "[DONE]" {
			// Prefer the server's count: a real server may pack
			// several tokens into one event.
			if res.OutputTokens == 0 {
				res.OutputTokens = contentEvents
			}
			return nil
		}
		var c chunk
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			return fmt.Errorf("bad stream event: %v", err)
		}
		if c.Error != nil {
			return fmt.Errorf("stream error: %s", c.Error.Message)
		}
		if c.Usage != nil {
			applyUsage(res, c.Usage)
		}
		for _, ch := range c.Choices {
			if ch.Delta.Content != "" || ch.Text != "" {
				if contentEvents == 0 {
					res.TTFT = time.Since(scheduled)
				}
				contentEvents++
			}
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("reading stream: %v", err)
	}
	return fmt.Errorf("stream ended without [DONE]")
}

// readJSON handles a non-streaming response. The whole answer arrives at
// once, so TTFT equals end-to-end latency.
func readJSON(body io.Reader, scheduled time.Time, res *Result) error {
	var c chunk
	if err := json.NewDecoder(body).Decode(&c); err != nil {
		return fmt.Errorf("bad response body: %v", err)
	}
	res.TTFT = time.Since(scheduled)
	if c.Usage != nil {
		applyUsage(res, c.Usage)
	}
	return nil
}

func applyUsage(res *Result, u *openai.Usage) {
	res.PromptTokens = u.PromptTokens
	res.OutputTokens = u.CompletionTokens
	if u.PromptTokensDetails != nil {
		res.CachedTokens = u.PromptTokensDetails.CachedTokens
	}
}
