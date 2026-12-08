// Package trace defines traces (lists of requests to replay in a benchmark)
// and generates made-up agent traces.
//
// A trace file has one JSON Record per line: the request body to send,
// plus labels (which session and turn it belongs to). It holds no send
// times; the load generator picks those, so one trace can be replayed at
// any request rate.
//
// Each conversation is written out in full in advance, replies included,
// because the load generator doesn't wait for answers before sending more
// (see "open-loop" in docs/GLOSSARY.md). A real agent would wait. Turns of
// many sessions are mixed together to space each session's turns out, but
// when the system is overloaded a turn can still arrive before the
// previous one has finished.
package trace

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
)

// Kinds of request in a trace.
const (
	KindAgent   = "agent"   // one turn of a multi-turn agent session
	KindOneShot = "oneshot" // a standalone chat request
)

// Record is one request in a trace.
type Record struct {
	Index     int             `json:"i"`                    // position in the trace, from 0
	Kind      string          `json:"kind"`                 // KindAgent or KindOneShot
	Session   string          `json:"session,omitempty"`    // agent session ID; empty for one-shot
	AgentType int             `json:"agent_type,omitempty"` // which agent; same agent = same system prompt and tools
	Turn      int             `json:"turn,omitempty"`       // turn number in the session, from 1
	Path      string          `json:"path"`                 // e.g. "/v1/chat/completions"
	Body      json.RawMessage `json:"body"`                 // request body, sent as-is
}

// Write writes records as JSON Lines.
func Write(w io.Writer, records []Record) error {
	bw := bufio.NewWriter(w)
	enc := json.NewEncoder(bw)
	for i := range records {
		if err := enc.Encode(&records[i]); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// Read reads a JSON Lines trace.
func Read(r io.Reader) ([]Record, error) {
	var out []Record
	dec := json.NewDecoder(r)
	for {
		var rec Record
		err := dec.Decode(&rec)
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("trace record %d: %w", len(out), err)
		}
		if rec.Path == "" || len(rec.Body) == 0 {
			return nil, fmt.Errorf("trace record %d: path and body are required", len(out))
		}
		out = append(out, rec)
	}
}
