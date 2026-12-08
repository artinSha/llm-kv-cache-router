package trace

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"testing"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
	"github.com/artinSha/llm-kv-cache-router/internal/prefix"
	"github.com/artinSha/llm-kv-cache-router/internal/tokenize"
)

func smallConfig() GenConfig {
	cfg := DefaultGenConfig()
	cfg.Sessions = 20
	cfg.ConcurrentSessions = 5
	cfg.SystemPromptTokens = 200
	cfg.ToolsTokens = 80
	return cfg
}

func hashes(t *testing.T, rec Record) []uint64 {
	t.Helper()
	var req openai.ChatCompletionRequest
	if err := json.Unmarshal(rec.Body, &req); err != nil {
		t.Fatal(err)
	}
	return prefix.BlockHashes(tokenize.Tokenize(openai.RenderChat(&req)), 16)
}

func TestGenerateDeterministic(t *testing.T) {
	a, _ := Generate(smallConfig())
	b, _ := Generate(smallConfig())
	var ba, bb bytes.Buffer
	Write(&ba, a)
	Write(&bb, b)
	if !bytes.Equal(ba.Bytes(), bb.Bytes()) {
		t.Fatal("same config produced different traces")
	}
	cfg := smallConfig()
	cfg.Seed = 2
	c, _ := Generate(cfg)
	var bc bytes.Buffer
	Write(&bc, c)
	if bytes.Equal(ba.Bytes(), bc.Bytes()) {
		t.Fatal("different seeds produced the same trace")
	}
}

func TestGenerateSessionStructure(t *testing.T) {
	cfg := smallConfig()
	recs, err := Generate(cfg)
	if err != nil {
		t.Fatal(err)
	}

	lastTurn := map[string]int{}
	lastHashes := map[string][]uint64{}
	oneShots := 0
	for i, r := range recs {
		if r.Index != i {
			t.Fatalf("record %d has index %d", i, r.Index)
		}
		if r.Kind == KindOneShot {
			oneShots++
			continue
		}
		if r.Turn != lastTurn[r.Session]+1 {
			t.Fatalf("session %s: turn %d after %d", r.Session, r.Turn, lastTurn[r.Session])
		}
		lastTurn[r.Session] = r.Turn

		// Each turn's prompt must extend the previous turn's prompt.
		h := hashes(t, r)
		if prev := lastHashes[r.Session]; prefix.CommonPrefixBlocks(prev, h) != len(prev) {
			t.Fatalf("session %s turn %d does not extend turn %d", r.Session, r.Turn, r.Turn-1)
		}
		lastHashes[r.Session] = h
	}

	if len(lastTurn) != cfg.Sessions {
		t.Errorf("got %d sessions, want %d", len(lastTurn), cfg.Sessions)
	}
	for s, n := range lastTurn {
		if n < cfg.MinTurns || n > cfg.MaxTurns {
			t.Errorf("session %s has %d turns", s, n)
		}
	}
	if frac := float64(oneShots) / float64(len(recs)); frac < 0.1 || frac > 0.3 {
		t.Errorf("one-shot fraction %.2f, configured %.2f", frac, cfg.OneShotFraction)
	}
}

// Sessions of the same agent type share the system prompt and tools, so
// their first turns share a long prefix; different types share almost
// nothing.
func TestGenerateAgentTypesSharePrefix(t *testing.T) {
	recs, _ := Generate(smallConfig())
	firstByType := map[int][]uint64{}
	sameType, diffType := -1, -1
	for _, r := range recs {
		if r.Kind != KindAgent || r.Turn != 1 {
			continue
		}
		h := hashes(t, r)
		if prev, ok := firstByType[r.AgentType]; ok && sameType < 0 {
			sameType = prefix.CommonPrefixBlocks(prev, h)
		}
		for typ, other := range firstByType {
			if typ != r.AgentType && diffType < 0 {
				diffType = prefix.CommonPrefixBlocks(other, h)
			}
		}
		firstByType[r.AgentType] = h
	}
	// ~200 system + ~80 tool tokens is well over 10 blocks of 16.
	if sameType < 10 {
		t.Errorf("same agent type shares %d blocks, want >= 10", sameType)
	}
	// Different types still share the first block or so: the rendered
	// tools JSON starts with the same boilerplate for every type, much as
	// real chat templates share a preamble. The prefix router must not
	// treat a match that short as real cache affinity.
	if diffType > 2 {
		t.Errorf("different agent types share %d blocks, want <= 2", diffType)
	}
}

func TestGenerateTextTokenCount(t *testing.T) {
	g := &generator{cfg: smallConfig(), rng: rand.New(rand.NewPCG(1, 1))}
	if n := tokenize.Count(g.text(500)); n != 500 {
		t.Fatalf("text(500) has %d tokens", n)
	}
}

func TestGenerateRejectsBadConfig(t *testing.T) {
	cfg := smallConfig()
	cfg.MaxTurns = 0
	if _, err := Generate(cfg); err == nil {
		t.Fatal("accepted MaxTurns < MinTurns")
	}
}

// The long-context preset should grow each session by ~875 tokens per turn
// (TraceLab's median append), and by turn 9+ the session's own history
// should be a large share (over 40%) of the prompt; in the default preset
// the shared system prompt and tools dominate instead.
func TestLongContextPresetShape(t *testing.T) {
	cfg := LongContextGenConfig()
	cfg.Sessions = 30
	recs, err := Generate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	promptTokens := func(r Record) int {
		var req openai.ChatCompletionRequest
		json.Unmarshal(r.Body, &req)
		return tokenize.Count(openai.RenderChat(&req))
	}

	first := map[string]int{}
	var growth []float64
	var lastShare []float64
	for _, r := range recs {
		if r.Kind != KindAgent {
			continue
		}
		n := promptTokens(r)
		if r.Turn == 1 {
			first[r.Session] = n
			continue
		}
		growth = append(growth, float64(n-first[r.Session])/float64(r.Turn-1))
		if r.Turn >= cfg.MinTurns+3 {
			lastShare = append(lastShare, float64(n-first[r.Session])/float64(n))
		}
	}
	mean := func(xs []float64) float64 {
		s := 0.0
		for _, x := range xs {
			s += x
		}
		return s / float64(len(xs))
	}
	// Role tags add a few tokens per message on top of the content.
	if g := mean(growth); g < 800 || g > 1000 {
		t.Errorf("mean growth per turn %.0f tokens, want ~875", g)
	}
	if s := mean(lastShare); s < 0.4 {
		t.Errorf("session history is %.0f%% of late-turn prompts, want a large share", 100*s)
	}
}

// The real-server options appear only when set, so existing traces stay
// byte-for-byte the same; tool_choice goes only with tools.
func TestGenerateRealServerOptions(t *testing.T) {
	plain, _ := Generate(smallConfig())
	for _, r := range plain {
		if bytes.Contains(r.Body, []byte("tool_choice")) || bytes.Contains(r.Body, []byte("ignore_eos")) {
			t.Fatalf("record %d has real-server options by default: %s", r.Index, r.Body)
		}
	}

	cfg := smallConfig()
	cfg.ToolChoice, cfg.IgnoreEOS = "none", true
	recs, err := Generate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		var req openai.ChatCompletionRequest
		if err := json.Unmarshal(r.Body, &req); err != nil {
			t.Fatal(err)
		}
		wantChoice := "none"
		if req.Tools == nil {
			wantChoice = ""
		}
		if req.ToolChoice != wantChoice || !req.IgnoreEOS {
			t.Fatalf("record %d (%s): tool_choice %q ignore_eos %v", r.Index, r.Kind, req.ToolChoice, req.IgnoreEOS)
		}
	}
}
