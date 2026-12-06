package loadgen

import (
	"encoding/csv"
	"io"
	"strconv"
	"time"
)

// csvHeader lists the per-request CSV columns. Times are milliseconds.
var csvHeader = []string{
	"index", "kind", "session", "turn", "warmup", "backend", "status",
	"scheduled_ms", "send_lag_ms", "ttft_ms", "e2e_ms",
	"prompt_tokens", "cached_tokens", "output_tokens", "error",
}

// WriteCSV writes one row per request. This raw data is the source of
// truth for a run: summaries and plots are recomputed from it, never
// edited by hand.
func WriteCSV(w io.Writer, results []Result) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(csvHeader); err != nil {
		return err
	}
	msStr := func(d time.Duration) string {
		return strconv.FormatFloat(ms(d), 'f', 3, 64)
	}
	for _, r := range results {
		row := []string{
			strconv.Itoa(r.Index), r.Kind, r.Session, strconv.Itoa(r.Turn),
			strconv.FormatBool(r.Warmup), r.Backend, strconv.Itoa(r.Status),
			msStr(r.Scheduled), msStr(r.SendLag), msStr(r.TTFT), msStr(r.E2E),
			strconv.Itoa(r.PromptTokens), strconv.Itoa(r.CachedTokens), strconv.Itoa(r.OutputTokens),
			r.Err,
		}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}
