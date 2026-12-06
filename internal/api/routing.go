// Package api is the gateway's OpenAI-compatible HTTP front end. It reads
// just enough of each request to route it, forwards the original bytes to
// the chosen backend, and relays the response, including SSE streams,
// back to the client unchanged.
package api

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
	"github.com/artinSha/llm-kv-cache-router/internal/prefix"
	"github.com/artinSha/llm-kv-cache-router/internal/router"
	"github.com/artinSha/llm-kv-cache-router/internal/tokenize"
)

// errBadRequest marks a request body the gateway can't route. It is
// answered with 400 instead of being forwarded.
var errBadRequest = errors.New("bad request")

// routingInfoChat extracts what the router needs from a chat request body.
func routingInfoChat(body []byte, blockSize int) (*router.Request, error) {
	var req openai.ChatCompletionRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("%w: %v", errBadRequest, err)
	}
	if len(req.Messages) == 0 {
		return nil, fmt.Errorf("%w: messages must not be empty", errBadRequest)
	}
	return routingInfo(openai.RenderChat(&req), blockSize), nil
}

// routingInfoCompletion extracts what the router needs from a completions
// request body.
func routingInfoCompletion(body []byte, blockSize int) (*router.Request, error) {
	var req openai.CompletionRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("%w: %v", errBadRequest, err)
	}
	return routingInfo(req.Prompt, blockSize), nil
}

// routingInfo tokenizes a prompt and computes its block hashes. This is
// the gateway's main per-request CPU cost, so it happens once, here, and
// every policy reuses the result.
func routingInfo(prompt string, blockSize int) *router.Request {
	tokens := tokenize.Tokenize(prompt)
	return &router.Request{
		PromptTokens: len(tokens),
		BlockHashes:  prefix.BlockHashes(tokens, blockSize),
	}
}
