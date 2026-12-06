// Package api is the gateway's HTTP server. For each request it reads the
// prompt, asks the router which backend should handle it, sends the
// original request there unchanged, and passes the reply (streamed or not)
// back to the client.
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

// errBadRequest marks a request body the gateway can't read. The client
// gets a 400 error and nothing is sent to a backend.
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

// routingInfo splits a prompt into tokens and block hashes, once per
// request, for whichever policy is in use.
func routingInfo(prompt string, blockSize int) *router.Request {
	tokens := tokenize.Tokenize(prompt)
	return &router.Request{
		PromptTokens: len(tokens),
		BlockHashes:  prefix.BlockHashes(tokens, blockSize),
	}
}
