// Command tracegen writes a synthetic agent trace as JSON Lines.
//
// Traces are deterministic for a given set of flags, so a benchmark only
// needs to record the flags, not the (large) trace file itself.
//
//	go run ./cmd/tracegen -sessions 200 -seed 1 -o traces/agent.jsonl
//	go run ./cmd/tracegen -preset long-context -o traces/long.jsonl
//
// -preset picks the starting config; any other flag given on the command
// line overrides that field of the preset.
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

// field binds one flag to one GenConfig field. copyTo copies that field's
// value from one config to another, so explicitly set flags can be laid
// over a preset.
type field struct {
	register func(fs *flag.FlagSet, cfg *trace.GenConfig)
	copyTo   func(dst, src *trace.GenConfig)
}

func intField(name, usage string, get func(*trace.GenConfig) *int) field {
	return field{
		register: func(fs *flag.FlagSet, c *trace.GenConfig) { fs.IntVar(get(c), name, *get(c), usage) },
		copyTo:   func(dst, src *trace.GenConfig) { *get(dst) = *get(src) },
	}
}

var fields = map[string]field{
	"seed": {
		register: func(fs *flag.FlagSet, c *trace.GenConfig) { fs.Uint64Var(&c.Seed, "seed", c.Seed, "random seed") },
		copyTo:   func(dst, src *trace.GenConfig) { dst.Seed = src.Seed },
	},
	"model": {
		register: func(fs *flag.FlagSet, c *trace.GenConfig) {
			fs.StringVar(&c.Model, "model", c.Model, "model name put in each request")
		},
		copyTo: func(dst, src *trace.GenConfig) { dst.Model = src.Model },
	},
	"oneshot-fraction": {
		register: func(fs *flag.FlagSet, c *trace.GenConfig) {
			fs.Float64Var(&c.OneShotFraction, "oneshot-fraction", c.OneShotFraction, "fraction of requests that are one-shot chats")
		},
		copyTo: func(dst, src *trace.GenConfig) { dst.OneShotFraction = src.OneShotFraction },
	},
	"sessions":            intField("sessions", "number of agent sessions", func(c *trace.GenConfig) *int { return &c.Sessions }),
	"concurrent-sessions": intField("concurrent-sessions", "sessions in progress at once", func(c *trace.GenConfig) *int { return &c.ConcurrentSessions }),
	"min-turns":           intField("min-turns", "minimum turns per session", func(c *trace.GenConfig) *int { return &c.MinTurns }),
	"max-turns":           intField("max-turns", "maximum turns per session", func(c *trace.GenConfig) *int { return &c.MaxTurns }),
	"agent-types":         intField("agent-types", "distinct system prompt + tools sets", func(c *trace.GenConfig) *int { return &c.AgentTypes }),
	"system-tokens":       intField("system-tokens", "mean system prompt size in tokens", func(c *trace.GenConfig) *int { return &c.SystemPromptTokens }),
	"tools-tokens":        intField("tools-tokens", "tool description tokens; JSON structure adds ~520 more", func(c *trace.GenConfig) *int { return &c.ToolsTokens }),
	"user-tokens":         intField("user-tokens", "mean user message size in tokens", func(c *trace.GenConfig) *int { return &c.UserTokens }),
	"assistant-tokens":    intField("assistant-tokens", "mean assistant reply size in tokens", func(c *trace.GenConfig) *int { return &c.AssistantTokens }),
	"oneshot-tokens":      intField("oneshot-tokens", "mean one-shot prompt size in tokens", func(c *trace.GenConfig) *int { return &c.OneShotTokens }),
	"max-tokens":          intField("max-tokens", "output tokens requested per request", func(c *trace.GenConfig) *int { return &c.MaxTokens }),
}

func main() {
	var presetNames []string
	for name := range trace.Presets {
		presetNames = append(presetNames, name)
	}
	slices.Sort(presetNames)

	// Flags are registered against the default config, so -help shows
	// the defaults. After parsing, the explicitly set ones are copied onto
	// the chosen preset.
	flagCfg := trace.DefaultGenConfig()
	fs := flag.NewFlagSet("tracegen", flag.ExitOnError)
	out := fs.String("o", "-", "output file (- for stdout)")
	preset := fs.String("preset", "default", "starting config: "+strings.Join(presetNames, ", "))
	for _, f := range fields {
		f.register(fs, &flagCfg)
	}
	fs.Parse(os.Args[1:])

	newCfg, ok := trace.Presets[*preset]
	if !ok {
		fail(fmt.Errorf("unknown preset %q (have %s)", *preset, strings.Join(presetNames, ", ")))
	}
	cfg := newCfg()
	fs.Visit(func(fl *flag.Flag) {
		if f, ok := fields[fl.Name]; ok {
			f.copyTo(&cfg, &flagCfg)
		}
	})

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
		len(recs), agent, len(recs)-agent, cfg.Sessions, *preset)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "tracegen:", err)
	os.Exit(2)
}
