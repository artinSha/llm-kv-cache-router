// Package trace defines the request traces the load generator replays, and
// generates synthetic agent traces.
//
// A trace is a JSON Lines file. Each line is one Record: a request body
// exactly as it will be sent, plus labels saying which session and turn it
// belongs to. Arrival *times* are not part of the trace. The load
// generator assigns them at replay time from the target request rate, so
// one trace can be replayed at many rates during a sweep.
//
// Because the load generator is open-loop (it sends at the scheduled time
// whether or not earlier requests have finished), conversations are fixed
// in the trace ahead of time, including the assistant replies. A real
// agent waits for each reply before sending the next turn. The trace
// interleaves many sessions so consecutive turns of one session are
// spread out, but under overload a turn can still arrive before the
// previous turn has finished.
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
	// Index is the request's position in the trace, from 0.
	Index int `json:"i"`
	// Kind is KindAgent or KindOneShot.
	Kind string `json:"kind"`
	// Session identifies the agent session; empty for one-shot requests.
	Session string `json:"session,omitempty"`
	// AgentType identifies the shared system prompt and tools the session
	// uses. Sessions of the same type share a long common prefix.
	AgentType int `json:"agent_type,omitempty"`
	// Turn is the turn number within the session, from 1.
	Turn int `json:"turn,omitempty"`
	// Path is the API path, e.g. "/v1/chat/completions".
	Path string `json:"path"`
	// Body is the request body, sent as-is.
	Body json.RawMessage `json:"body"`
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
