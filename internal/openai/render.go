package openai

import (
	"bytes"
	"encoding/json"
	"strings"
)

// RenderChat turns a chat request into one block of text, so it can be
// split into tokens and compared with other prompts.
//
// Real servers format chats in their own model-specific way. That doesn't
// matter here as long as the same request always gives the same text and
// adding a message to a conversation only adds text at the end. Tools come
// first, then messages in order.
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

// writeCompactJSON writes JSON with spacing removed, so the same tools
// formatted differently still produce the same text. Invalid JSON is
// written as-is.
func writeCompactJSON(b *strings.Builder, raw json.RawMessage) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		b.Write(raw)
		return
	}
	b.Write(buf.Bytes())
}
