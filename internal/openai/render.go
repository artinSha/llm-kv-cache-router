package openai

import (
	"bytes"
	"encoding/json"
	"strings"
)

// RenderChat flattens a chat request into the text a model would see, so
// it can be tokenized for prefix hashing.
//
// A real backend applies the model's chat template, which we don't know
// here. That doesn't matter as long as rendering is deterministic and keeps
// order: tools first (templates usually put them in the system prompt),
// then messages in order. A conversation that grows by appending messages
// then renders to text that grows by appending, so earlier turns stay a
// shared prefix.
func RenderChat(r *ChatCompletionRequest) string {
	var b strings.Builder
	if len(r.Tools) > 0 {
		b.WriteString("<tools>\n")
		writeCompactJSON(&b, r.Tools)
		b.WriteString("\n</tools>\n")
	}
	for _, m := range r.Messages {
		b.WriteString("<")
		b.WriteString(m.Role)
		b.WriteString(">\n")
		b.WriteString(string(m.Content))
		if len(m.ToolCalls) > 0 {
			b.WriteString("\n")
			writeCompactJSON(&b, m.ToolCalls)
		}
		b.WriteString("\n</")
		b.WriteString(m.Role)
		b.WriteString(">\n")
	}
	return b.String()
}

// writeCompactJSON writes raw JSON with insignificant whitespace removed,
// so two clients that format the same tool definitions differently still
// produce the same prefix. Invalid JSON is written as-is.
func writeCompactJSON(b *strings.Builder, raw json.RawMessage) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		b.Write(raw)
		return
	}
	b.Write(buf.Bytes())
}
