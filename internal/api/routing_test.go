package api

import (
	"errors"
	"strings"
	"testing"

	"github.com/artinSha/llm-kv-cache-router/internal/prefix"
)

func TestRoutingInfoChatSharesPrefixAcrossTurns(t *testing.T) {
	sys := strings.Repeat("You are an agent with tools. ", 30)
	turn1 := `{"messages":[{"role":"system","content":"` + sys + `"},{"role":"user","content":"ls"}]}`
	turn2 := `{"messages":[{"role":"system","content":"` + sys + `"},{"role":"user","content":"ls"},` +
		`{"role":"assistant","content":"a.go b.go"},{"role":"user","content":"cat a.go"}]}`

	r1, err := routingInfoChat([]byte(turn1), 16)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := routingInfoChat([]byte(turn2), 16)
	if err != nil {
		t.Fatal(err)
	}
	if r1.PromptTokens == 0 || r2.PromptTokens <= r1.PromptTokens {
		t.Fatalf("prompt tokens: turn1 %d, turn2 %d", r1.PromptTokens, r2.PromptTokens)
	}
	// Every full block of turn 1 should appear at the start of turn 2.
	if got := prefix.CommonPrefixBlocks(r1.BlockHashes, r2.BlockHashes); got != len(r1.BlockHashes) {
		t.Errorf("turn 2 shares %d of turn 1's %d blocks", got, len(r1.BlockHashes))
	}
}

func TestRoutingInfoCompletion(t *testing.T) {
	r, err := routingInfoCompletion([]byte(`{"prompt":"one two six"}`), 1)
	if err != nil {
		t.Fatal(err)
	}
	if r.PromptTokens != 3 || len(r.BlockHashes) != 3 {
		t.Fatalf("got %+v", r)
	}
}

func TestRoutingInfoRejectsBadBodies(t *testing.T) {
	for _, body := range []string{``, `{`, `{"messages":[]}`, `{"messages":"hi"}`} {
		if _, err := routingInfoChat([]byte(body), 16); !errors.Is(err, errBadRequest) {
			t.Errorf("chat %q: err = %v, want errBadRequest", body, err)
		}
	}
	if _, err := routingInfoCompletion([]byte(`{"prompt":["a","b"]}`), 16); !errors.Is(err, errBadRequest) {
		t.Errorf("array prompt: err = %v, want errBadRequest", err)
	}
}
