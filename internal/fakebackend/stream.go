package fakebackend

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
)

// streamTokens sends a job's output as Server-Sent Events, one event per
// token, each at the time the cost model says it's ready. makeChunk builds
// the event for token i; finish is non-nil only on the last token.
// makeUsage builds the final usage-only event, sent if includeUsage is set.
//
// If the client disconnects, the request context is cancelled and the loop
// stops right away, freeing the slot for other requests, as a real server
// aborts a cancelled sequence.
func streamTokens(ctx context.Context, w http.ResponseWriter, j *job, includeUsage bool,
	makeChunk func(i int, finish *string) any, makeUsage func() any) {

	flusher, ok := w.(http.Flusher)
	if !ok {
		openai.WriteError(w, http.StatusInternalServerError, "server_error", "streaming unsupported by response writer")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	send := func(data []byte) error {
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}
	sendJSON := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return send(b)
	}

	finish := "length"
	for i := range j.outputTokens {
		if err := sleepUntil(ctx, j.tokenReadyAt(i)); err != nil {
			return
		}
		var f *string
		if i == j.outputTokens-1 {
			f = &finish
		}
		if err := sendJSON(makeChunk(i, f)); err != nil {
			return
		}
	}
	if includeUsage {
		if err := sendJSON(makeUsage()); err != nil {
			return
		}
	}
	_ = send([]byte("[DONE]"))
}

func (s *Server) streamChat(w http.ResponseWriter, r *http.Request, j *job, includeUsage bool) {
	chunk := func(choices []openai.ChatChunkChoice, usage *openai.Usage) openai.ChatCompletionChunk {
		return openai.ChatCompletionChunk{
			ID: j.id, Object: "chat.completion.chunk", Created: j.created, Model: j.model,
			Choices: choices, Usage: usage,
		}
	}
	streamTokens(r.Context(), w, j, includeUsage,
		func(i int, finish *string) any {
			delta := openai.ResponseText{Content: outputToken(i)}
			if i == 0 {
				delta.Role = "assistant"
			}
			return chunk([]openai.ChatChunkChoice{{Delta: delta, FinishReason: finish}}, nil)
		},
		func() any {
			// The usage chunk has an empty (not null) choices array, as in
			// the OpenAI API.
			return chunk([]openai.ChatChunkChoice{}, j.usage())
		})
}

func (s *Server) streamCompletion(w http.ResponseWriter, r *http.Request, j *job, includeUsage bool) {
	chunk := func(choices []openai.CompletionChoice, usage *openai.Usage) openai.Completion {
		return openai.Completion{
			ID: j.id, Object: "text_completion", Created: j.created, Model: j.model,
			Choices: choices, Usage: usage,
		}
	}
	streamTokens(r.Context(), w, j, includeUsage,
		func(i int, finish *string) any {
			return chunk([]openai.CompletionChoice{{Text: outputToken(i), FinishReason: finish}}, nil)
		},
		func() any {
			return chunk([]openai.CompletionChoice{}, j.usage())
		})
}
