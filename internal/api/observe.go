package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/metrics"
	"github.com/artinSha/llm-kv-cache-router/internal/openai"
)

// statusWriter remembers the status code sent to the client, for metrics.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Flush passes flushes through, so streaming still works.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the real writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// code is the status code as a metric label; "none" if nothing was sent
// (the client left first).
func (w *statusWriter) code() string {
	if w.status == 0 {
		return "none"
	}
	return strconv.Itoa(w.status)
}

// streamTimer records TTFT and the time between events of one streamed
// reply, and the token counts in its final usage event.
type streamTimer struct {
	m     *metrics.Metrics
	start time.Time // when the request arrived at the gateway
	last  time.Time // when the previous event was sent
}

var promptTokensKey = []byte(`"prompt_tokens"`)

func (t *streamTimer) event(ev []byte) {
	now := time.Now()
	if t.last.IsZero() {
		t.m.TTFT.Observe(now.Sub(t.start).Seconds())
	} else {
		t.m.InterToken.Observe(now.Sub(t.last).Seconds())
	}
	t.last = now

	// Only the usage event (one per stream) is decoded.
	if !bytes.Contains(ev, promptTokensKey) {
		return
	}
	var chunk struct {
		Usage *openai.Usage `json:"usage"`
	}
	data := bytes.TrimSpace(bytes.TrimPrefix(ev, []byte("data:")))
	if json.Unmarshal(data, &chunk) != nil || chunk.Usage == nil {
		return
	}
	t.m.PromptTokens.Add(float64(chunk.Usage.PromptTokens))
	if d := chunk.Usage.PromptTokensDetails; d != nil {
		t.m.CachedTokens.Add(float64(d.CachedTokens))
	}
}
