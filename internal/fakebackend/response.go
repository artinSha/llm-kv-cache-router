package fakebackend

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
)

// job is one running request, with its timing already worked out.
type job struct {
	chat         bool // reply in chat format or plain-text completion format
	id           string
	model        string
	created      int64
	promptTokens int
	cachedTokens int
	outputTokens int
	firstToken   time.Time     // when output token 0 is ready
	decode       time.Duration // time between output tokens
	release      func()        // frees the request's slot
}

// tokenReadyAt returns when output token i is ready.
func (j *job) tokenReadyAt(i int) time.Time {
	return j.firstToken.Add(time.Duration(i) * j.decode)
}

// stream sends the reply as SSE events (see docs/GLOSSARY.md), one per
// output token, each at the time it's ready. If the client disconnects,
// ctx ends and the loop stops, freeing the slot.
func (j *job) stream(ctx context.Context, w http.ResponseWriter, includeUsage bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		openai.WriteError(w, http.StatusInternalServerError, "server_error", "streaming not supported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	send := func(data string) error {
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}
	sendJSON := func(v any) error {
		b, _ := json.Marshal(v) // our own response types always encode
		return send(string(b))
	}

	for i := range j.outputTokens {
		if sleepUntil(ctx, j.tokenReadyAt(i)) != nil || sendJSON(j.chunk(i)) != nil {
			return
		}
	}
	if includeUsage && sendJSON(j.usageChunk()) != nil {
		return
	}
	send("[DONE]")
}

// finishReason is "length" because replies always stop at max_tokens.
var finishReason = "length"

// chunk returns the streaming event for output token i. The first chat
// chunk names the speaker ("assistant"); the last one says why it stopped.
func (j *job) chunk(i int) any {
	var finish *string
	if i == j.outputTokens-1 {
		finish = &finishReason
	}
	if !j.chat {
		return j.completion([]openai.CompletionChoice{{Text: outputToken(i), FinishReason: finish}}, nil)
	}
	delta := openai.ResponseText{Content: outputToken(i)}
	if i == 0 {
		delta.Role = "assistant"
	}
	return j.chatChunk([]openai.ChatChunkChoice{{Delta: delta, FinishReason: finish}}, nil)
}

// usageChunk returns the final streaming event with token counts. Its
// choices list is empty, not null, as in the OpenAI API.
func (j *job) usageChunk() any {
	if !j.chat {
		return j.completion([]openai.CompletionChoice{}, j.usage())
	}
	return j.chatChunk([]openai.ChatChunkChoice{}, j.usage())
}

// fullResponse returns the whole reply as one non-streaming response.
func (j *job) fullResponse() any {
	text := outputText(j.outputTokens)
	if !j.chat {
		return j.completion([]openai.CompletionChoice{{Text: text, FinishReason: &finishReason}}, j.usage())
	}
	return openai.ChatCompletion{
		ID: j.id, Object: "chat.completion", Created: j.created, Model: j.model,
		Choices: []openai.ChatChoice{{
			Message:      openai.ResponseText{Role: "assistant", Content: text},
			FinishReason: finishReason,
		}},
		Usage: j.usage(),
	}
}

func (j *job) chatChunk(choices []openai.ChatChunkChoice, usage *openai.Usage) openai.ChatCompletionChunk {
	return openai.ChatCompletionChunk{
		ID: j.id, Object: "chat.completion.chunk", Created: j.created, Model: j.model,
		Choices: choices, Usage: usage,
	}
}

func (j *job) completion(choices []openai.CompletionChoice, usage *openai.Usage) openai.Completion {
	return openai.Completion{
		ID: j.id, Object: "text_completion", Created: j.created, Model: j.model,
		Choices: choices, Usage: usage,
	}
}

func (j *job) usage() *openai.Usage {
	return &openai.Usage{
		PromptTokens:        j.promptTokens,
		CompletionTokens:    j.outputTokens,
		TotalTokens:         j.promptTokens + j.outputTokens,
		PromptTokensDetails: &openai.PromptTokensDetails{CachedTokens: j.cachedTokens},
	}
}

// fillerWords make up the fake replies, one word per output token.
var fillerWords = []string{"lorem", "ipsum", "dolor", "sit", "amet", "consectetur", "adipiscing", "elit"}

func outputToken(i int) string {
	return fillerWords[i%len(fillerWords)] + " "
}

func outputText(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(outputToken(i))
	}
	return b.String()
}
