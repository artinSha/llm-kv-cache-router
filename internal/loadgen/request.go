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

// BackendHeader is the reply header, set by the gateway, naming the backend
// that served the request.
const BackendHeader = "X-Routed-To"

// Result is the outcome of one request, as the client saw it.
//
// Times are measured from when the request was *supposed* to be sent. If
// the load generator itself runs late, that delay still counts, instead of
// quietly disappearing. SendLag shows how late it was, to spot runs where
// the generator couldn't keep up.
type Result struct {
	Index   int
	Kind    string
	Session string
	Turn    int
	// Warmup results are sent but left out of summaries.
	Warmup bool

	Backend string
	Status  int

	Scheduled time.Duration // planned send time, from the start of the run
	SendLag   time.Duration // how late it was actually sent
	TTFT      time.Duration // planned send -> first output token
	E2E       time.Duration // planned send -> reply complete

	PromptTokens int
	CachedTokens int
	OutputTokens int
	// CachedReported is whether the server sent cached_tokens at all
	// (vLLM may not), as opposed to sending 0.
	CachedReported bool

	// Err is empty on success.
	Err string
}

// newResult starts a Result with the record's labels filled in.
func newResult(rec trace.Record, scheduled time.Duration) Result {
	return Result{Index: rec.Index, Kind: rec.Kind, Session: rec.Session, Turn: rec.Turn, Scheduled: scheduled}
}

// OK reports whether the request completed successfully.
func (r *Result) OK() bool { return r.Err == "" }

// Send sends one request now and measures it, for tools that check a
// server one request at a time (cmd/preflight).
func Send(ctx context.Context, client *http.Client, baseURL string, rec trace.Record) Result {
	now := time.Now()
	return sendOne(ctx, client, baseURL, rec, now, now)
}

// sendOne sends rec to baseURL and measures it. scheduled is when it was
// supposed to be sent.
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

// chunk is one streamed event: a piece of reply (chat or completions
// format), the final token counts, or an error from the gateway.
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

// readStream reads a streamed reply. It records the time of the first
// event with reply text, and the token counts from the last event.
func readStream(body io.Reader, scheduled time.Time, res *Result) error {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	contentEvents := 0
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue // blank lines between events
		}
		if data == "[DONE]" {
			// Prefer the server's own count (real servers may put
			// several tokens in one event).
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

// readJSON reads a non-streamed reply. It arrives all at once, so the
// first token arrives with the last.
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
		res.CachedReported = true
	}
}
