// Package openai defines the parts of the OpenAI API format (see
// docs/GLOSSARY.md) that this project reads or writes. Fields the project
// doesn't use are left out on purpose.
package openai

import (
	"encoding/json"
	"fmt"
)

// ChatCompletionRequest is the body of POST /v1/chat/completions.
type ChatCompletionRequest struct {
	Model    string        `json:"model"`
	Messages []ChatMessage `json:"messages"`
	// Tools are descriptions of functions the model may call. They're part
	// of the prompt, so they're kept (as raw JSON) for prompt matching.
	Tools               json.RawMessage `json:"tools,omitempty"`
	MaxTokens           *int            `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int            `json:"max_completion_tokens,omitempty"`
	Stream              bool            `json:"stream,omitempty"`
	StreamOptions       *StreamOptions  `json:"stream_options,omitempty"`

	// ToolChoice ("auto", "none", ...) says whether the model may call the
	// tools. vLLM rejects the default "auto" unless started with tool
	// parsing on, so traces meant for vLLM can send "none".
	ToolChoice string `json:"tool_choice,omitempty"`
	// IgnoreEOS is a vLLM extension: keep generating to max_tokens even
	// after the model's end-of-text token, so every reply has the length
	// the trace asks for, as with the fake backend. Other servers ignore it.
	IgnoreEOS bool `json:"ignore_eos,omitempty"`
}

// OutputLimit returns the requested maximum reply length in tokens, or 0
// if not set. The newer max_completion_tokens field wins over max_tokens.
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
// text prompt is supported (the API also allows lists).
type CompletionRequest struct {
	Model         string         `json:"model"`
	Prompt        string         `json:"prompt"`
	MaxTokens     *int           `json:"max_tokens,omitempty"`
	Stream        bool           `json:"stream,omitempty"`
	StreamOptions *StreamOptions `json:"stream_options,omitempty"`
}

// OutputLimit returns the requested maximum reply length in tokens, or 0
// if not set.
func (r *CompletionRequest) OutputLimit() int {
	if r.MaxTokens != nil {
		return *r.MaxTokens
	}
	return 0
}

// StreamOptions controls extra streaming output.
type StreamOptions struct {
	// IncludeUsage asks for a last event with token counts.
	IncludeUsage bool `json:"include_usage"`
}

// ChatMessage is one message in a chat conversation.
type ChatMessage struct {
	Role    string         `json:"role"`
	Content MessageContent `json:"content"`
	// ToolCalls and ToolCallID are only needed as prompt text, so they're
	// kept as raw JSON.
	ToolCalls  json.RawMessage `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
}

// MessageContent is a message's text. The API sends either a string or a
// list of parts; both become plain text here. Non-text parts are ignored.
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

// PromptTokensDetails says how many prompt tokens the server found in its
// cache. vLLM reports this too, so benchmarks can measure real cache hits.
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

// ChatCompletionChunk is one event of a streamed chat reply.
type ChatCompletionChunk struct {
	ID      string            `json:"id"`
	Object  string            `json:"object"` // "chat.completion.chunk"
	Created int64             `json:"created"`
	Model   string            `json:"model"`
	Choices []ChatChunkChoice `json:"choices"`
	Usage   *Usage            `json:"usage,omitempty"`
}

// ChatChunkChoice is the content of one streamed chat event.
// FinishReason is null except in the last event.
type ChatChunkChoice struct {
	Index        int          `json:"index"`
	Delta        ResponseText `json:"delta"`
	FinishReason *string      `json:"finish_reason"`
}

// Completion is a /v1/completions reply. Streamed events use the same
// shape, each holding one piece of the text.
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
