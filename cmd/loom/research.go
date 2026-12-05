package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/Sj0605-DataSci/loom/assets"
	"github.com/Sj0605-DataSci/loom/internal/eval"
	"github.com/Sj0605-DataSci/loom/internal/modal"
	"github.com/Sj0605-DataSci/loom/internal/rsi"
	"github.com/Sj0605-DataSci/loom/internal/workspace"
)

// suiteFlags are shared by eval and improve.
type suiteFlags struct {
	modelFlags
	parallel, repeats int
	prompt            string
}

// parse parses args; extra registers a command's own flags on the same set.
func (f *suiteFlags) parse(name string, args []string, extra func(*flag.FlagSet)) (*flag.FlagSet, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	f.register(fs)
	if extra != nil {
		extra(fs)
	}
	fs.IntVar(&f.parallel, "j", 2, "tasks at once")
	fs.IntVar(&f.repeats, "n", 1, "runs per task")
	fs.StringVar(&f.prompt, "prompt", "", "system prompt file (default: the built-in prompt)")
	if err := fs.Parse(args); err != nil {
		return nil, exitCode(2)
	}
	if fs.NArg() != 1 {
		return nil, errors.New("give one suite directory")
	}
	return fs, nil
}

func (f *suiteFlags) systemPrompt() (string, error) {
	if f.prompt == "" {
		return assets.Prompt, nil
	}
	raw, err := os.ReadFile(f.prompt)
	return string(raw), err
}

// runner runs the agent headless on one eval task, each in its own session.
func (f *suiteFlags) runner() eval.Runner {
	return func(ctx context.Context, t eval.Task, work, prompt string) (eval.Outcome, error) {
		cfg := f.config(work)
		cfg.Stream = false
		if t.MaxCostUSD > 0 {
			cfg.MaxCostUSD = t.MaxCostUSD
		}
		s, err := openSession(sessionSpec{Dir: workspace.NewSessionDir(work), Config: cfg, Prompt: prompt,
			OnContext: contextFor(work)})
		if err != nil {
			return eval.Outcome{}, err
		}
		defer s.Close()
		if err := s.Submit(t.Prompt); err != nil {
			return eval.Outcome{}, err
		}
		status, reply := s.Run(ctx)
		return eval.Outcome{Status: string(status), Reply: reply, CostUSD: s.Meta.CostUSD, Turns: s.Meta.Turn,
			Session: s.Dir()}, nil
	}
}

func evalCmd(args []string) error {
	var f suiteFlags
	fs, err := f.parse("eval", args, nil)
	if err != nil {
		return err
	}
	tasks, err := eval.Load(fs.Arg(0))
	if err != nil {
		return err
	}
	prompt, err := f.systemPrompt()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	results := eval.Run(ctx, tasks, prompt, f.runner(), eval.Options{Parallel: f.parallel, Repeats: f.repeats})
	out := filepath.Join(workspace.Home(), "evals", time.Now().Format("20060102-150405")+".jsonl")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	if err := eval.WriteResults(out, results); err != nil {
		return err
	}
	for _, r := range results {
		mark := "FAIL"
		if r.Pass {
			mark = "pass"
		}
		fmt.Printf("%s  %-30s %-18s $%.2f  %4.0fs  %s\n", mark, r.Task, r.Status, r.CostUSD, r.ElapsedS, r.Session)
	}
	s := eval.Summarize(results)
	fmt.Printf("\n%d/%d passed (%.0f%%), $%.2f · results: %s\n", s.Passed, s.Runs, 100*s.PassRate, s.CostUSD, out)
	return nil
}

func improveCmd(args []string) error {
	var f suiteFlags
	var rounds int
	var auto bool
	sub, err := f.parse("improve", args, func(fs *flag.FlagSet) {
		fs.IntVar(&rounds, "rounds", 3, "proposals to try")
		fs.BoolVar(&auto, "auto", false, "apply a promoted prompt and keep improving from it (default: stop for approval)")
	})
	if err != nil {
		return err
	}
	tasks, err := eval.Load(sub.Arg(0))
	if err != nil {
		return err
	}
	prompt, err := f.systemPrompt()
	if err != nil {
		return err
	}
	dir := filepath.Join(workspace.Home(), "improve", time.Now().Format("20060102-150405"))
	l := &rsi.Loop{Tasks: tasks, Run: f.runner(), Options: eval.Options{Parallel: f.parallel, Repeats: f.repeats},
		Propose: f.proposer(dir), Dir: dir, Rounds: rounds, AutoPromote: auto,
		Log: func(s string) { fmt.Fprintln(os.Stderr, "improve:", s) }}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	final, err := l.Improve(ctx, prompt)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "final.md")
	if err := os.WriteFile(path, []byte(final), 0o644); err != nil {
		return err
	}
	fmt.Printf("ledger: %s\nprompt: %s\n", filepath.Join(dir, "ledger.jsonl"), path)
	return nil
}

// proposer asks an agent session to rewrite the prompt, given the failed runs and their transcripts.
func (f *suiteFlags) proposer(dir string) rsi.Proposer {
	return func(ctx context.Context, current string, failures []eval.Result, round int) (string, error) {
		work := filepath.Join(dir, fmt.Sprintf("propose-%02d", round))
		if err := os.MkdirAll(work, 0o755); err != nil {
			return "", err
		}
		cur, out := filepath.Join(work, "current.md"), filepath.Join(work, "candidate.md")
		if err := os.WriteFile(cur, []byte(current), 0o644); err != nil {
			return "", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s is the system prompt of a research agent harness (one bash tool, a transcript the "+
			"agent edits, a meter). Runs of an eval suite with it failed as listed below; each session directory "+
			"holds transcript.json and log/journal.jsonl. Find why they failed, then write an improved system "+
			"prompt to %s. Keep it short and descriptive of the environment.\n\nFailed runs:\n", cur, out)
		for _, r := range failures {
			fmt.Fprintf(&b, "- %s: status %s, session %s\n  check output: %s\n", r.Task, r.Status, r.Session,
				strings.ReplaceAll(strings.TrimSpace(r.Check), "\n", " | "))
		}
		if len(failures) == 0 {
			b.WriteString("(none: look for cost and turn reductions instead)\n")
		}
		s, err := openSession(sessionSpec{Dir: workspace.NewSessionDir(work), Config: f.config(work),
			Display: newTerminal(os.Stderr), OnContext: contextFor(work)})
		if err != nil {
			return "", err
		}
		defer s.Close()
		if err := s.Submit(b.String()); err != nil {
			return "", err
		}
		s.Run(ctx)
		raw, err := os.ReadFile(out)
		if err != nil {
			return "", fmt.Errorf("the proposer wrote no candidate: %w", err)
		}
		return string(raw), nil
	}
}

func modalCmd(args []string) error {
	fs := flag.NewFlagSet("modal", flag.ContinueOnError)
	gpu := fs.String("gpu", "", "GPU type, e.g. L4, A100, H100 (default: CPU)")
	dir := fs.String("dir", "", "local directory to upload as the working directory")
	pip := fs.String("pip", "", "comma-separated Python packages to install, e.g. torch,unsloth")
	timeout := fs.Int("timeout", 0, "seconds (default 4 hours)")
	bin := fs.String("bin", os.Getenv("LOOM_LINUX_BIN"), "linux/amd64 loom binary (default: loom-linux-amd64 "+
		"next to this one)")
	if err := fs.Parse(args); err != nil {
		return exitCode(2)
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return errors.New("usage: loom modal [flags] -- TASK [loom flags]")
	}
	if *bin == "" {
		if self, err := os.Executable(); err == nil {
			*bin = filepath.Join(filepath.Dir(self), "loom-linux-amd64")
		}
	}
	if _, err := os.Stat(*bin); err != nil {
		return fmt.Errorf("no linux binary at %s: run `make linux`, or pass --bin", *bin)
	}
	var pkgs []string
	if *pip != "" {
		pkgs = strings.Split(*pip, ",")
	}
	fmt.Fprintln(os.Stderr, "loom: the API keys set here are sent to Modal as a secret for this run")
	return modal.Run(context.Background(), modal.Options{Task: rest[0], Args: rest[1:], Binary: *bin, Workdir: *dir,
		GPU: *gpu, TimeoutS: *timeout, Pip: pkgs, EnvKeys: modal.DefaultEnvKeys})
}
