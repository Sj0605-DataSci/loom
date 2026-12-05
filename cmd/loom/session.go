package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Sj0605-DataSci/loom/assets"
	"github.com/Sj0605-DataSci/loom/internal/agent"
	"github.com/Sj0605-DataSci/loom/internal/provider"
	"github.com/Sj0605-DataSci/loom/internal/tools"
	"github.com/Sj0605-DataSci/loom/internal/trace"
	"github.com/Sj0605-DataSci/loom/internal/workspace"
)

// modelFlags are the flags every command that runs an agent shares.
type modelFlags struct {
	model, provider, base, keyEnv, effort string
	maxCost                               float64
	noStream                              bool
}

func (m *modelFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&m.model, "model", "", "model, e.g. claude-opus-5-5, gpt-6.2-astra, ollama/qwen3:32b, hf/ORG/NAME")
	fs.StringVar(&m.provider, "provider", "", "provider preset (default: from the model)")
	fs.StringVar(&m.base, "api-base", "", "API base URL, overriding the preset's")
	fs.StringVar(&m.keyEnv, "api-key-env", "", "environment variable holding the API key")
	fs.StringVar(&m.effort, "effort", "", "reasoning effort: low | medium | high | xhigh | max")
	fs.Float64Var(&m.maxCost, "max-cost", 0, "stop when a session's cost passes this many USD")
	fs.BoolVar(&m.noStream, "no-stream", false, "wait for whole responses instead of streaming")
}

// config applies the flags to the defaults.
func (m *modelFlags) config(workdir string) agent.Config {
	cfg := agent.DefaultConfig()
	cfg.Workdir = workdir
	if m.model != "" {
		cfg.Provider, cfg.Model = provider.Resolve(m.model)
		if cfg.Provider != "anthropic" {
			cfg.Effort, cfg.Fallbacks = "", false // each server has its own effort scale, or none
		}
	}
	if m.provider != "" {
		cfg.Provider = m.provider
	}
	set(&cfg.APIBase, m.base)
	set(&cfg.Effort, m.effort)
	cfg.APIKeyEnv = provider.Presets[cfg.Provider].KeyEnv
	set(&cfg.APIKeyEnv, m.keyEnv)
	cfg.MaxCostUSD = m.maxCost
	cfg.Stream = !m.noStream
	return cfg
}

func set(dst *string, v string) {
	if v != "" {
		*dst = v
	}
}

// sessionSpec is everything needed to open one session.
type sessionSpec struct {
	Dir       string
	Config    agent.Config
	Prompt    string         // system prompt for a new session; "" = the built-in one
	Display   agent.Observer // nil = none
	OnContext func() string  // the context block for the first message
}

// session is an open agent with the resources it holds.
type session struct {
	*agent.Agent
	journal *agent.Journal
	context func() string
}

func (s *session) Close() error { return s.journal.Close() }

// Submit sends the person's text, opening the session's first message with the context block.
func (s *session) Submit(text string) error {
	if s.Empty() && s.context != nil {
		text = s.context() + text
	}
	return s.Agent.Submit(text)
}

// openSession wires an agent: store, saved config, provider, the bash tool, journal, display and tracing.
func openSession(spec sessionSpec) (*session, error) {
	store, err := agent.OpenStore(spec.Dir)
	if err != nil {
		return nil, err
	}
	cfg, err := agent.LoadConfig(store, spec.Config)
	if err != nil {
		return nil, err
	}
	key := ""
	if cfg.APIKeyEnv != "" {
		key = os.Getenv(cfg.APIKeyEnv)
	}
	prov, err := provider.New(cfg.Provider, provider.Options{Base: cfg.APIBase, Key: key, Fallbacks: cfg.Fallbacks})
	if err != nil {
		return nil, err
	}
	journal, err := agent.OpenJournal(store.Path("log/journal.jsonl"))
	if err != nil {
		return nil, err
	}
	observers := []agent.Observer{journal}
	if spec.Display != nil {
		observers = append(observers, spec.Display)
	}
	if t := trace.FromEnv(filepath.Base(spec.Dir)); t != nil {
		observers = append(observers, t)
	}
	prompt := spec.Prompt
	if prompt == "" {
		prompt = assets.Prompt
	}
	a, err := agent.New(agent.Deps{Store: store, Config: cfg, Provider: prov, Prompt: prompt, Observers: observers,
		Tools: agent.NewToolset(&agent.Bash{Workdir: cfg.Workdir, MaxChars: cfg.ToolOutputMaxChars,
			DefaultTimeout: time.Duration(cfg.BashTimeoutS) * time.Second,
			Env:            []string{"LOOM_SESSION=" + store.Dir, "PATH=" + pathWithSelf()}})})
	if err != nil {
		journal.Close()
		return nil, err
	}
	return &session{Agent: a, journal: journal, context: spec.OnContext}, nil
}

// contextFor is the context block of a session in cwd, with the skills installed.
func contextFor(cwd string) func() string {
	return func() string {
		skills := filepath.Join(workspace.Home(), "skills")
		if err := workspace.InstallSkills(assets.Skills, "skills", skills); err != nil {
			fmt.Fprintln(os.Stderr, "loom:", err)
		}
		return workspace.Context{
			Cwd: cwd, Platform: tools.ProbeFS().Line(),
			Commands:    "loom tool --help (paper search, BibTeX, PDF text, datasets, filesystems, trace export)",
			Instruction: workspace.InstructionFiles(cwd),
			Skills:      workspace.ListSkills(skills, filepath.Join(cwd, ".loom", "skills")),
		}.Block()
	}
}

// pathWithSelf puts this binary's directory first on PATH, so the model's `loom tool` is this loom.
func pathWithSelf() string {
	self, err := os.Executable()
	if err != nil {
		return os.Getenv("PATH")
	}
	return filepath.Dir(self) + string(os.PathListSeparator) + os.Getenv("PATH")
}

func toolsEnv() tools.Env {
	return tools.Env{Ctx: context.Background(), Stdout: os.Stdout, Stderr: os.Stderr, HTTP: tools.DefaultHTTP, Getenv: os.Getenv}
}
