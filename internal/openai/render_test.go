package openai

import (
	"encoding/json"
	"strings"
	"testing"
)

func chat(tools string, msgs ...ChatMessage) *ChatCompletionRequest {
	r := &ChatCompletionRequest{Messages: msgs}
	if tools != "" {
		r.Tools = json.RawMessage(tools)
	}
	return r
}

func msg(role, content string) ChatMessage {
	return ChatMessage{Role: role, Content: MessageContent(content)}
}

// The next turn of a conversation must render to an extension of the
// previous turn, or prefix routing can't find the shared prefix.
func TestRenderChatGrowingConversationIsPrefix(t *testing.T) {
	tools := `[{"type":"function","function":{"name":"ls"}}]`
	turn1 := chat(tools, msg("system", "You are an agent."), msg("user", "list files"))
	turn2 := chat(tools, msg("system", "You are an agent."), msg("user", "list files"),
		msg("assistant", "a.txt b.txt"), msg("user", "open a.txt"))

	r1, r2 := RenderChat(turn1), RenderChat(turn2)
	if !strings.HasPrefix(r2, r1) {
		t.Fatalf("turn 2 rendering does not start with turn 1:\n%s\n---\n%s", r1, r2)
	}
}

func TestRenderChatToolFormattingIgnored(t *testing.T) {
	a := chat(`[{"name": "ls"}]`, msg("user", "hi"))
	b := chat("[\n  {\"name\":\"ls\"}\n]", msg("user", "hi"))
	if RenderChat(a) != RenderChat(b) {
		t.Fatal("tool JSON whitespace changed the rendered prompt")
	}
}

func TestRenderChatIncludesToolCalls(t *testing.T) {
	m := msg("assistant", "")
	m.ToolCalls = json.RawMessage(`[{"id":"1","function":{"name":"ls"}}]`)
	if !strings.Contains(RenderChat(chat("", m)), `"name":"ls"`) {
		t.Fatal("tool calls missing from rendered prompt")
	}
}
