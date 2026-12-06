package trace

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
)

// GenConfig describes a synthetic workload. Token counts are approximate
// (measured with package tokenize) and vary ±50% around the given mean.
type GenConfig struct {
	Seed  uint64
	Model string

	// Sessions is the number of multi-turn agent sessions in the trace.
	Sessions int
	// ConcurrentSessions is how many sessions are in progress at once.
	// Requests are drawn from these at random, so a larger value spreads
	// one session's turns further apart and means more distinct prefixes
	// competing for cache space at any moment.
	ConcurrentSessions int
	// MinTurns and MaxTurns bound the turns per session.
	MinTurns, MaxTurns int

	// AgentTypes is the number of distinct (system prompt, tools) pairs.
	// Sessions of one type share that whole prefix, like many users of
	// the same agent product.
	AgentTypes         int
	SystemPromptTokens int
	// ToolsTokens is the total size of the tool *descriptions*. The JSON
	// structure of the 8 tool definitions adds about 520 tokens on top,
	// because the tokenizer makes every punctuation character a token.
	// Real tool schemas are similarly punctuation-heavy.
	ToolsTokens int

	// UserTokens is the mean size of a user message (a task or a tool
	// result); AssistantTokens the mean size of an assistant reply kept
	// in the history.
	UserTokens      int
	AssistantTokens int

	// OneShotFraction is the share of requests that are standalone
	// one-shot chats with no shared prefix, of mean size OneShotTokens.
	OneShotFraction float64
	OneShotTokens   int

	// MaxTokens is the output length requested by every request.
	MaxTokens int
}

// DefaultGenConfig is a moderate agent workload: 4 agent products with
// ~3k-token shared prefixes (1.5k system prompt, ~1.5k tools including
// JSON structure), sessions of 4–12 turns, 20% one-shot traffic.
func DefaultGenConfig() GenConfig {
	return GenConfig{
		Seed:               1,
		Model:              "fake-model",
		Sessions:           200,
		ConcurrentSessions: 32,
		MinTurns:           4,
		MaxTurns:           12,
		AgentTypes:         4,
		SystemPromptTokens: 1500,
		ToolsTokens:        1000,
		UserTokens:         80,
		AssistantTokens:    200,
		OneShotFraction:    0.2,
		OneShotTokens:      300,
		MaxTokens:          64,
	}
}

// LongContextGenConfig is a coding-agent-like workload with much longer
// prompts than DefaultGenConfig. The per-call shape follows TraceLab's
// measurements of Claude Code and Codex sessions
// (https://arxiv.org/abs/2606.30560): each call appends a median of ~875
// new tokens (tool results plus the previous reply), outputs a median of
// ~214 tokens, and sessions average ~8.8 calls.
//
// Here that becomes 661-token user messages + 214-token assistant replies
// (875 per turn), 214 output tokens, and 6–12 turns (mean 9).
//
// The absolute context size is scaled down. TraceLab's median prefix is
// ~119K tokens; here sessions start from a ~8.5K-token shared prefix and
// grow to ~16K. Full 119K-token histories would make traces hundreds of
// MB, since every record stores its whole prompt. What carries over is the
// structure: per-session history, not the shared system prompt, makes up
// most of the prompt, and the working set of concurrent sessions is larger
// than one backend's cache.
func LongContextGenConfig() GenConfig {
	cfg := DefaultGenConfig()
	cfg.MinTurns = 6
	cfg.MaxTurns = 12
	cfg.SystemPromptTokens = 6000
	cfg.ToolsTokens = 2000 // + ~520 tokens of JSON structure
	cfg.UserTokens = 661
	cfg.AssistantTokens = 214
	cfg.MaxTokens = 214
	return cfg
}

// Presets maps preset names, as used by tracegen -preset, to configs.
var Presets = map[string]func() GenConfig{
	"default":      DefaultGenConfig,
	"long-context": LongContextGenConfig,
}

func (c *GenConfig) validate() error {
	switch {
	case c.Sessions < 0, c.ConcurrentSessions < 1:
		return fmt.Errorf("sessions must be >= 0 and concurrent sessions >= 1")
	case c.MinTurns < 1 || c.MaxTurns < c.MinTurns:
		return fmt.Errorf("need 1 <= min turns <= max turns")
	case c.AgentTypes < 1:
		return fmt.Errorf("agent types must be >= 1")
	case c.OneShotFraction < 0 || c.OneShotFraction >= 1:
		return fmt.Errorf("one-shot fraction must be in [0, 1)")
	case c.MaxTokens < 1:
		return fmt.Errorf("max tokens must be >= 1")
	}
	return nil
}

// Generate builds a trace from cfg. The same config, seed included,
// always gives the same trace.
func Generate(cfg GenConfig) ([]Record, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	g := &generator{cfg: cfg, rng: rand.New(rand.NewPCG(cfg.Seed, 0x7261636b))}

	// Shared prefixes per agent type, generated up front.
	types := make([]agentType, cfg.AgentTypes)
	for i := range types {
		types[i] = agentType{
			system: fmt.Sprintf("You are agent type %d. ", i) + g.text(g.around(cfg.SystemPromptTokens)),
			tools:  g.tools(i),
		}
	}

	var (
		records []Record
		active  []*session
		started int
	)
	for started < cfg.Sessions || len(active) > 0 {
		for len(active) < cfg.ConcurrentSessions && started < cfg.Sessions {
			typ := g.rng.IntN(cfg.AgentTypes)
			active = append(active, &session{
				id:    fmt.Sprintf("s%04d", started),
				typ:   typ,
				turns: cfg.MinTurns + g.rng.IntN(cfg.MaxTurns-cfg.MinTurns+1),
				messages: []openai.ChatMessage{
					{Role: "system", Content: openai.MessageContent(types[typ].system)},
				},
			})
			started++
		}

		if g.rng.Float64() < cfg.OneShotFraction {
			records = append(records, g.oneShot(len(records)))
			continue
		}

		i := g.rng.IntN(len(active))
		s := active[i]
		records = append(records, g.nextTurn(len(records), s, types[s.typ].tools))
		if s.turn == s.turns {
			active = append(active[:i], active[i+1:]...)
		}
	}
	return records, nil
}

type agentType struct {
	system string
	tools  json.RawMessage
}

type session struct {
	id       string
	typ      int
	turns    int // total turns this session will have
	turn     int // turns emitted so far
	messages []openai.ChatMessage
}

type generator struct {
	cfg GenConfig
	rng *rand.Rand
}

// nextTurn emits the session's next request: the history so far plus a
// new user message. It then appends a fixed assistant reply to the
// history, ready for the following turn.
func (g *generator) nextTurn(index int, s *session, tools json.RawMessage) Record {
	s.turn++
	s.messages = append(s.messages, openai.ChatMessage{
		Role: "user", Content: openai.MessageContent(g.text(g.around(g.cfg.UserTokens))),
	})
	rec := Record{
		Index:     index,
		Kind:      KindAgent,
		Session:   s.id,
		AgentType: s.typ,
		Turn:      s.turn,
		Path:      "/v1/chat/completions",
		Body:      g.body(s.messages, tools),
	}
	s.messages = append(s.messages, openai.ChatMessage{
		Role: "assistant", Content: openai.MessageContent(g.text(g.around(g.cfg.AssistantTokens))),
	})
	return rec
}

func (g *generator) oneShot(index int) Record {
	msgs := []openai.ChatMessage{
		{Role: "user", Content: openai.MessageContent(g.text(g.around(g.cfg.OneShotTokens)))},
	}
	return Record{Index: index, Kind: KindOneShot, Path: "/v1/chat/completions", Body: g.body(msgs, nil)}
}

// body builds a streaming chat request. Streaming with usage lets the load
// generator measure time to first token and read cached-token counts.
func (g *generator) body(msgs []openai.ChatMessage, tools json.RawMessage) json.RawMessage {
	maxTokens := g.cfg.MaxTokens
	b, err := json.Marshal(openai.ChatCompletionRequest{
		Model:         g.cfg.Model,
		Messages:      msgs,
		Tools:         tools,
		MaxTokens:     &maxTokens,
		Stream:        true,
		StreamOptions: &openai.StreamOptions{IncludeUsage: true},
	})
	if err != nil {
		panic(err) // only plain strings and ints: can't fail
	}
	return b
}

// tools builds a JSON tool-definition array for an agent type, with about
// ToolsTokens tokens of description spread across 8 tools, plus ~520
// tokens of JSON structure.
func (g *generator) tools(agentType int) json.RawMessage {
	const n = 8
	type fn struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	}
	type tool struct {
		Type     string `json:"type"`
		Function fn     `json:"function"`
	}
	ts := make([]tool, n)
	for i := range ts {
		ts[i] = tool{Type: "function", Function: fn{
			Name:        fmt.Sprintf("tool_%d_%d", agentType, i),
			Description: g.text(max(g.cfg.ToolsTokens/n, 1)),
			Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
		}}
	}
	b, _ := json.Marshal(ts)
	return b
}

// around returns a size uniformly distributed in [mean/2, 3*mean/2].
func (g *generator) around(mean int) int {
	if mean <= 1 {
		return max(mean, 0)
	}
	return mean/2 + g.rng.IntN(mean+1)
}

// text returns n random lowercase words of 1–4 letters. With package
// tokenize each such word is exactly one token, so n words ≈ n tokens.
func (g *generator) text(n int) string {
	var b strings.Builder
	b.Grow(n * 4)
	for i := range n {
		if i > 0 {
			b.WriteByte(' ')
		}
		for range 1 + g.rng.IntN(4) {
			b.WriteByte(byte('a' + g.rng.IntN(26)))
		}
	}
	return b.String()
}
