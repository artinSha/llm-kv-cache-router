package trace

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
)

// GenConfig describes a made-up workload. Sizes are in tokens (as counted
// by package tokenize) and each actual size varies ±50% around the value.
type GenConfig struct {
	Seed  uint64
	Model string

	Sessions int // number of agent conversations
	// ConcurrentSessions is how many conversations are in progress at
	// once. More means each one's turns are further apart, and more
	// different prompts compete for cache space.
	ConcurrentSessions int
	MinTurns, MaxTurns int // turns per conversation

	// AgentTypes is the number of different agents. Conversations with the
	// same agent start with the same system prompt and tools, like many
	// users of one product.
	AgentTypes         int
	SystemPromptTokens int
	// ToolsTokens is the size of the tool descriptions. The JSON around
	// the 8 tools adds ~520 more tokens, since each punctuation mark is a
	// token.
	ToolsTokens int

	UserTokens      int // size of each new user message (a task or tool output)
	AssistantTokens int // size of each earlier reply kept in the history

	// OneShotFraction is the share of requests that are single questions
	// unrelated to any conversation, each about OneShotTokens long.
	OneShotFraction float64
	OneShotTokens   int

	MaxTokens int // reply length every request asks for

	// For real servers (see bench/VLLM.md): ToolChoice is sent as
	// tool_choice when not empty, and IgnoreEOS asks vLLM for exactly
	// MaxTokens tokens per reply.
	ToolChoice string
	IgnoreEOS  bool
}

// DefaultGenConfig is a light agent workload: 4 agents, each with a ~3k-token
// shared start (1.5k system prompt + ~1.5k tools), conversations of 4–12
// turns, and 20% single questions. Prompts are short, so the shared start
// is most of each prompt.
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

// LongContextGenConfig is a coding-agent-like workload where each
// conversation's own history makes up much of the prompt.
//
// Its shape follows TraceLab's measurements of real coding-agent sessions
// (https://arxiv.org/abs/2606.30560): each turn adds ~875 tokens, replies
// are ~214 tokens, and conversations average ~9 turns. Here: 661-token user
// messages + 214-token replies per turn, 6–12 turns.
//
// Sizes are scaled down: prompts grow from ~8.5K to ~16K tokens, where
// TraceLab's typical prompt is ~119K. Full size would make trace files
// hundreds of MB, since each line stores its whole prompt.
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

// Presets are the named workloads tracegen -preset accepts.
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

// Generate builds a trace from cfg. The same cfg always gives the same trace.
func Generate(cfg GenConfig) ([]Record, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	g := &generator{cfg: cfg, rng: rand.New(rand.NewPCG(cfg.Seed, 0x7261636b))}

	// Each agent's system prompt and tools, made once and shared.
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

// nextTurn makes the session's next request (history so far + a new user
// message), then adds a made-up reply to the history for the next turn.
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

// body builds a streamed chat request that asks for token counts at the
// end, so the load generator can measure time to first token and cache hits.
func (g *generator) body(msgs []openai.ChatMessage, tools json.RawMessage) json.RawMessage {
	maxTokens := g.cfg.MaxTokens
	b, err := json.Marshal(openai.ChatCompletionRequest{
		Model:         g.cfg.Model,
		Messages:      msgs,
		Tools:         tools,
		MaxTokens:     &maxTokens,
		Stream:        true,
		StreamOptions: &openai.StreamOptions{IncludeUsage: true},
		ToolChoice:    g.toolChoice(tools),
		IgnoreEOS:     g.cfg.IgnoreEOS,
	})
	if err != nil {
		panic(err) // only plain strings and ints: can't fail
	}
	return b
}

// toolChoice is the configured tool_choice, sent only with tools: it has
// no meaning without them.
func (g *generator) toolChoice(tools json.RawMessage) string {
	if tools == nil {
		return ""
	}
	return g.cfg.ToolChoice
}

// tools builds the JSON list of 8 tool descriptions for an agent, with
// ToolsTokens tokens of description between them.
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

// around returns a random size between mean/2 and 3*mean/2.
func (g *generator) around(mean int) int {
	if mean <= 1 {
		return max(mean, 0)
	}
	return mean/2 + g.rng.IntN(mean+1)
}

// text returns n random words of 1–4 letters, which package tokenize counts
// as exactly n tokens.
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
