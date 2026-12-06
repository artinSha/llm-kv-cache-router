// Command tracegen writes a synthetic agent trace as JSON Lines.
//
// Traces are deterministic for a given set of flags, so a benchmark only
// needs to record the flags, not the (large) trace file itself.
//
//	go run ./cmd/tracegen -sessions 200 -seed 1 -o traces/agent.jsonl
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/artinSha/llm-kv-cache-router/internal/trace"
)

func main() {
	cfg := trace.DefaultGenConfig()
	out := flag.String("o", "-", "output file (- for stdout)")
	flag.Uint64Var(&cfg.Seed, "seed", cfg.Seed, "random seed")
	flag.StringVar(&cfg.Model, "model", cfg.Model, "model name put in each request")
	flag.IntVar(&cfg.Sessions, "sessions", cfg.Sessions, "number of agent sessions")
	flag.IntVar(&cfg.ConcurrentSessions, "concurrent-sessions", cfg.ConcurrentSessions, "sessions in progress at once")
	flag.IntVar(&cfg.MinTurns, "min-turns", cfg.MinTurns, "minimum turns per session")
	flag.IntVar(&cfg.MaxTurns, "max-turns", cfg.MaxTurns, "maximum turns per session")
	flag.IntVar(&cfg.AgentTypes, "agent-types", cfg.AgentTypes, "distinct system prompt + tools sets")
	flag.IntVar(&cfg.SystemPromptTokens, "system-tokens", cfg.SystemPromptTokens, "mean system prompt size in tokens")
	flag.IntVar(&cfg.ToolsTokens, "tools-tokens", cfg.ToolsTokens, "tool description tokens; JSON structure adds ~520 more")
	flag.IntVar(&cfg.UserTokens, "user-tokens", cfg.UserTokens, "mean user message size in tokens")
	flag.IntVar(&cfg.AssistantTokens, "assistant-tokens", cfg.AssistantTokens, "mean assistant reply size in tokens")
	flag.Float64Var(&cfg.OneShotFraction, "oneshot-fraction", cfg.OneShotFraction, "fraction of requests that are one-shot chats")
	flag.IntVar(&cfg.OneShotTokens, "oneshot-tokens", cfg.OneShotTokens, "mean one-shot prompt size in tokens")
	flag.IntVar(&cfg.MaxTokens, "max-tokens", cfg.MaxTokens, "output tokens requested per request")
	flag.Parse()

	recs, err := trace.Generate(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tracegen:", err)
		os.Exit(2)
	}

	var w io.Writer = os.Stdout
	if *out != "-" {
		f, err := os.Create(*out)
		if err != nil {
			fmt.Fprintln(os.Stderr, "tracegen:", err)
			os.Exit(1)
		}
		defer f.Close()
		w = f
	}
	if err := trace.Write(w, recs); err != nil {
		fmt.Fprintln(os.Stderr, "tracegen:", err)
		os.Exit(1)
	}

	agent := 0
	for _, r := range recs {
		if r.Kind == trace.KindAgent {
			agent++
		}
	}
	fmt.Fprintf(os.Stderr, "wrote %d requests (%d agent turns, %d one-shot) across %d sessions\n",
		len(recs), agent, len(recs)-agent, cfg.Sessions)
}
