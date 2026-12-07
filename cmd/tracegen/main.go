// Command tracegen writes a synthetic agent trace (see package trace).
//
// The same flags always produce the same trace, so benchmarks record the
// flags instead of storing the large trace file.
//
//	go run ./cmd/tracegen -o traces/agent.jsonl
//	go run ./cmd/tracegen -preset long-context -sessions 50 -o traces/long.jsonl
//
// -preset picks the starting settings; other flags override them.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/artinSha/llm-kv-cache-router/internal/trace"
)

func main() {
	// Find -preset before defining the other flags, so their defaults
	// (and -help) come from the chosen preset.
	preset := presetArg(os.Args[1:])
	newCfg, ok := trace.Presets[preset]
	if !ok {
		fail(fmt.Errorf("unknown preset %q (have %s)", preset, strings.Join(presetNames(), ", ")))
	}
	cfg := newCfg()

	out := flag.String("o", "-", "output file (- for stdout)")
	flag.String("preset", preset, "starting settings: "+strings.Join(presetNames(), ", "))
	flag.Uint64Var(&cfg.Seed, "seed", cfg.Seed, "random seed")
	flag.StringVar(&cfg.Model, "model", cfg.Model, "model name put in each request")
	flag.IntVar(&cfg.Sessions, "sessions", cfg.Sessions, "number of agent sessions")
	flag.IntVar(&cfg.ConcurrentSessions, "concurrent-sessions", cfg.ConcurrentSessions, "sessions in progress at once")
	flag.IntVar(&cfg.MinTurns, "min-turns", cfg.MinTurns, "minimum turns per session")
	flag.IntVar(&cfg.MaxTurns, "max-turns", cfg.MaxTurns, "maximum turns per session")
	flag.IntVar(&cfg.AgentTypes, "agent-types", cfg.AgentTypes, "number of distinct agents (system prompt + tools)")
	flag.IntVar(&cfg.SystemPromptTokens, "system-tokens", cfg.SystemPromptTokens, "average system prompt size in tokens")
	flag.IntVar(&cfg.ToolsTokens, "tools-tokens", cfg.ToolsTokens, "tool description tokens (the JSON around them adds ~520)")
	flag.IntVar(&cfg.UserTokens, "user-tokens", cfg.UserTokens, "average user message size in tokens")
	flag.IntVar(&cfg.AssistantTokens, "assistant-tokens", cfg.AssistantTokens, "average assistant reply size in tokens")
	flag.Float64Var(&cfg.OneShotFraction, "oneshot-fraction", cfg.OneShotFraction, "fraction of requests that are single questions")
	flag.IntVar(&cfg.OneShotTokens, "oneshot-tokens", cfg.OneShotTokens, "average single-question size in tokens")
	flag.IntVar(&cfg.MaxTokens, "max-tokens", cfg.MaxTokens, "reply length requested by every request")
	flag.StringVar(&cfg.ToolChoice, "tool-choice", cfg.ToolChoice, `tool_choice sent with tools, e.g. "none" for vLLM (default: not sent)`)
	flag.BoolVar(&cfg.IgnoreEOS, "ignore-eos", cfg.IgnoreEOS, "ask vLLM for exactly -max-tokens tokens per reply (ignore_eos)")
	flag.Parse()

	recs, err := trace.Generate(cfg)
	if err != nil {
		fail(err)
	}

	var w io.Writer = os.Stdout
	if *out != "-" {
		f, err := os.Create(*out)
		if err != nil {
			fail(err)
		}
		defer f.Close()
		w = f
	}
	if err := trace.Write(w, recs); err != nil {
		fail(err)
	}

	agent := 0
	for _, r := range recs {
		if r.Kind == trace.KindAgent {
			agent++
		}
	}
	fmt.Fprintf(os.Stderr, "wrote %d requests (%d agent turns, %d one-shot) across %d sessions [preset %s]\n",
		len(recs), agent, len(recs)-agent, cfg.Sessions, preset)
}

// presetArg returns the value of -preset in args, or "default". Like the
// flag package it accepts -preset x, --preset x and -preset=x.
func presetArg(args []string) string {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			continue // a flag's value, not a flag
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(a[1:], "-"), "=")
		switch {
		case name != "preset":
		case hasValue:
			return value
		case i+1 < len(args):
			return args[i+1]
		}
	}
	return "default"
}

func presetNames() []string {
	var names []string
	for name := range trace.Presets {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "tracegen:", err)
	os.Exit(2)
}
