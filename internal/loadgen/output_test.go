package loadgen

import (
	"bytes"
	"encoding/csv"
	"testing"
	"time"
)

func TestWriteCSV(t *testing.T) {
	results := []Result{
		{Index: 0, Kind: "agent", Session: "s1", Turn: 1, Backend: "a", Status: 200,
			TTFT: 1500 * time.Microsecond, E2E: 20 * time.Millisecond, PromptTokens: 100, CachedTokens: 64, OutputTokens: 8},
		{Index: 1, Kind: "oneshot", Warmup: true, Err: `status 500: {"error":"x, y"}`},
	}
	var buf bytes.Buffer
	if err := WriteCSV(&buf, results); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want header + 2", len(rows))
	}
	for _, row := range rows {
		if len(row) != len(csvHeader) {
			t.Fatalf("row has %d columns, want %d", len(row), len(csvHeader))
		}
	}
	col := func(row int, name string) string {
		for i, h := range csvHeader {
			if h == name {
				return rows[row][i]
			}
		}
		t.Fatalf("no column %q", name)
		return ""
	}
	if col(1, "ttft_ms") != "1.500" || col(1, "cached_tokens") != "64" || col(1, "backend") != "a" {
		t.Errorf("row 1 = %v", rows[1])
	}
	// Commas and quotes in errors must survive CSV escaping.
	if col(2, "error") != `status 500: {"error":"x, y"}` || col(2, "warmup") != "true" {
		t.Errorf("row 2 = %v", rows[2])
	}
}
