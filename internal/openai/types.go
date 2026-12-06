// Package openai holds the subset of the OpenAI wire format that this
// project reads or writes.
//
// The gateway forwards request bodies to backends unchanged, so it only
// decodes the fields it needs for routing (the prompt, model, stream flag).
// The fake backend uses the same types to build responses. Fields we don't
// use are left out on purpose. Supporting everything the API accepts is not
// the goal.
package openai

import (
	"encoding/json"
	"fmt"
)

// ChatCompletionRequest is the body of POST /v1/chat/completions.
type ChatCompletionRequest struct {
	Model    string        `json:"model"`
	Messages []ChatMessage `json:"messages"`
	// Tools are kept as raw JSON. Agent workloads send the same tool
	// definitions every turn, and they're part of the prompt the model
	// sees, so they count toward the shared prefix.
	Tools               json.RawMessage `json:"tools,omitempty"`
	MaxTokens           *int            `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int            `json:"max_completion_tokens,omitempty"`
	Stream              bool            `json:"stream,omitempty"`
	StreamOptions       *StreamOptions  `json:"stream_options,omitempty"`
}

// OutputLimit returns the requested maximum output tokens, preferring the
// newer max_completion_tokens field, or 0 if neither is set.
func (r *ChatCompletionRequest) OutputLimit() int {
	switch {
	case r.MaxCompletionTokens != nil:
		return *r.MaxCompletionTokens
	case r.MaxTokens != nil:
		return *r.MaxTokens
	}
	return 0
}

// CompletionRequest is the body of POST /v1/completions. Only a single
// string prompt is supported; the API also allows arrays of prompts or of
// token IDs, which agent workloads don't use.
type CompletionRequest struct {
	Model         string         `json:"model"`
	Prompt        string         `json:"prompt"`
	MaxTokens     *int           `json:"max_tokens,omitempty"`
	Stream        bool           `json:"stream,omitempty"`
	StreamOptions *StreamOptions `json:"stream_options,omitempty"`
}

// StreamOptions controls extra streaming output.
type StreamOptions struct {
	// IncludeUsage asks for a final chunk carrying token usage.
	IncludeUsage bool `json:"include_usage"`
}

// ChatMessage is one message in a chat conversation.
type ChatMessage struct {
	Role    string         `json:"role"`
	Content MessageContent `json:"content"`
	// ToolCalls and ToolCallID are kept raw: we only need them as prompt
	// text, never as structured data.
	ToolCalls  json.RawMessage `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
}

// MessageContent is a message's text. The API accepts either a plain
// string or an array of content parts; both decode to the joined text.
// Non-text parts (images, audio) are ignored.
type MessageContent string

func (c *MessageContent) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*c = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*c = MessageContent(s)
		return nil
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &parts); err != nil {
		return fmt.Errorf("message content must be a string or an array of parts: %w", err)
	}
	var text string
	for _, p := range parts {
		if p.Type == "text" {
			text += p.Text
		}
	}
	*c = MessageContent(text)
	return nil
}

// Usage reports token counts for a request.
type Usage struct {
	PromptTokens        int                  `json:"prompt_tokens"`
	CompletionTokens    int                  `json:"completion_tokens"`
	TotalTokens         int                  `json:"total_tokens"`
	PromptTokensDetails *PromptTokensDetails `json:"prompt_tokens_details,omitempty"`
}

// PromptTokensDetails breaks down prompt tokens. CachedTokens is how many
// prompt tokens were served from the backend's prefix cache. vLLM reports
// it too, which lets benchmarks measure the real cache hit rate.
type PromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens"`
}

// ChatCompletion is a non-streaming chat response.
type ChatCompletion struct {
	ID      string       `json:"id"`
	Object  string       `json:"object"` // "chat.completion"
	Created int64        `json:"created"`
	Model   string       `json:"model"`
	Choices []ChatChoice `json:"choices"`
	Usage   *Usage       `json:"usage,omitempty"`
}

// ChatChoice is one choice of a non-streaming chat response.
type ChatChoice struct {
	Index        int          `json:"index"`
	Message      ResponseText `json:"message"`
	FinishReason string       `json:"finish_reason"`
}

// ResponseText is the assistant message in a chat response, or the delta
// in a streaming chunk.
type ResponseText struct {
	Role    string `json:"role,omitempty"`
	Content string `json:"content"`
}

// ChatCompletionChunk is one SSE event of a streaming chat response.
type ChatCompletionChunk struct {
	ID      string            `json:"id"`
	Object  string            `json:"object"` // "chat.completion.chunk"
	Created int64             `json:"created"`
	Model   string            `json:"model"`
	Choices []ChatChunkChoice `json:"choices"`
	Usage   *Usage            `json:"usage,omitempty"`
}

// ChatChunkChoice is one choice inside a streaming chat chunk.
// FinishReason is null until the last content chunk.
type ChatChunkChoice struct {
	Index        int          `json:"index"`
	Delta        ResponseText `json:"delta"`
	FinishReason *string      `json:"finish_reason"`
}

// Completion is a /v1/completions response. The same shape is used for
// streaming chunks, with Text holding one piece of output.
type Completion struct {
	ID      string             `json:"id"`
	Object  string             `json:"object"` // "text_completion"
	Created int64              `json:"created"`
	Model   string             `json:"model"`
	Choices []CompletionChoice `json:"choices"`
	Usage   *Usage             `json:"usage,omitempty"`
}

// CompletionChoice is one choice of a completions response.
type CompletionChoice struct {
	Index        int     `json:"index"`
	Text         string  `json:"text"`
	FinishReason *string `json:"finish_reason"`
}

// ErrorResponse is the error body the API returns on failure.
type ErrorResponse struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail describes an API error.
type ErrorDetail struct {
	Message string `json:"message"`
	Type    string `json:"type"`
}
