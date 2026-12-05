// Package eval runs a suite of tasks through an agent and checks each result with a script.
//
// A suite is a directory with one folder per task:
//
//	<task>/task.md     what the agent is asked (required)
//	<task>/check.sh    exits 0 when the work in $LOOM_EVAL_WORKDIR is right (required)
//	<task>/setup.sh    prepares the workdir before the agent starts (optional)
//	<task>/files/      copied into the workdir (optional)
//	<task>/task.json   {"protected": true, "timeout_s": 1800, "max_cost_usd": 2} (optional)
//
// Protected tasks are the ones an improvement may never regress (see package rsi).
package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type Task struct {
	Name       string  `json:"name"`
	Dir        string  `json:"-"`
	Prompt     string  `json:"-"`
	Protected  bool    `json:"protected"`
	TimeoutS   int     `json:"timeout_s"`
	MaxCostUSD float64 `json:"max_cost_usd"`
}

// Outcome is what an agent run reports back to the eval.
type Outcome struct {
	Status  string  `json:"status"`
	Reply   string  `json:"reply"`
	CostUSD float64 `json:"cost_usd"`
	Turns   int     `json:"turns"`
	Session string  `json:"session"`
}

// Runner runs the agent on one task in workdir with the given system prompt. Callers supply it, so the eval knows
// nothing about providers or sessions.
type Runner func(ctx context.Context, t Task, workdir, systemPrompt string) (Outcome, error)

type Result struct {
	Task      string  `json:"task"`
	Protected bool    `json:"protected"`
	Pass      bool    `json:"pass"`
	Check     string  `json:"check_output"`
	ElapsedS  float64 `json:"elapsed_s"`
	Error     string  `json:"error,omitempty"`
	Outcome
}

// Load reads every task folder in dir.
func Load(dir string) ([]Task, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var tasks []Task
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		t, err := loadTask(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("task %s: %w", e.Name(), err)
		}
		tasks = append(tasks, t)
	}
	if len(tasks) == 0 {
		return nil, fmt.Errorf("no tasks in %s", dir)
	}
	return tasks, nil
}

func loadTask(dir string) (Task, error) {
	t := Task{Name: filepath.Base(dir), Dir: dir, TimeoutS: 1800}
	prompt, err := os.ReadFile(filepath.Join(dir, "task.md"))
	if err != nil {
		return t, err
	}
	t.Prompt = string(prompt)
	if _, err := os.Stat(filepath.Join(dir, "check.sh")); err != nil {
		return t, errors.New("check.sh is missing")
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "task.json")); err == nil {
		if err := json.Unmarshal(raw, &t); err != nil {
			return t, fmt.Errorf("task.json: %w", err)
		}
		t.Name = filepath.Base(dir)
	}
	return t, nil
}

// Options control a suite run.
type Options struct {
	Parallel int    // tasks at once; 0 = 1
	Repeats  int    // runs per task, to measure variance; 0 = 1
	WorkRoot string // where each run's workdir is created; "" = a temp dir
}

// Run runs every task and checks it. Results come back sorted by task, then repeat.
func Run(ctx context.Context, tasks []Task, systemPrompt string, run Runner, o Options) []Result {
	parallel, repeats := max(o.Parallel, 1), max(o.Repeats, 1)
	type job struct {
		t Task
		n int
	}
	jobs := make(chan job)
	results := make([]Result, 0, len(tasks)*repeats)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				r := runOne(ctx, j.t, j.n, systemPrompt, run, o.WorkRoot)
				mu.Lock()
				results = append(results, r)
				mu.Unlock()
			}
		}()
	}
	for _, t := range tasks {
		for n := range repeats {
			jobs <- job{t, n}
		}
	}
	close(jobs)
	wg.Wait()
	sort.SliceStable(results, func(i, j int) bool { return results[i].Task < results[j].Task })
	return results
}

func runOne(ctx context.Context, t Task, n int, prompt string, run Runner, root string) Result {
	r := Result{Task: t.Name, Protected: t.Protected}
	start := time.Now()
	defer func() { r.ElapsedS = time.Since(start).Seconds() }()
	work, err := os.MkdirTemp(root, fmt.Sprintf("%s-%d-", t.Name, n))
	if err != nil {
		r.Error = err.Error()
		return r
	}
	if err := prepare(ctx, t, work); err != nil {
		r.Error = "setup: " + err.Error()
		return r
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(t.TimeoutS)*time.Second)
	defer cancel()
	r.Outcome, err = run(tctx, t, work, prompt)
	if err != nil {
		r.Error = err.Error()
	}
	// The check runs even after an agent error: partial work can still be right.
	out, err := script(ctx, filepath.Join(t.Dir, "check.sh"), work)
	r.Check, r.Pass = clip(out, 4000), err == nil
	return r
}

func prepare(ctx context.Context, t Task, work string) error {
	if files := filepath.Join(t.Dir, "files"); exists(files) {
		if err := os.CopyFS(work, os.DirFS(files)); err != nil {
			return err
		}
	}
	if setup := filepath.Join(t.Dir, "setup.sh"); exists(setup) {
		if out, err := script(ctx, setup, work); err != nil {
			return fmt.Errorf("%w: %s", err, clip(out, 1000))
		}
	}
	return nil
}

func script(ctx context.Context, path, work string) (string, error) {
	cmd := exec.CommandContext(ctx, "bash", path)
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "LOOM_EVAL_WORKDIR="+work)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return !errors.Is(err, fs.ErrNotExist)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:] // the end of a check's output says why it failed
}

// Summary is a suite's score.
type Summary struct {
	Runs, Passed int
	PassRate     float64
	CostUSD      float64
	ByTask       map[string]float64 // pass rate per task
}

func Summarize(results []Result) Summary {
	s := Summary{ByTask: map[string]float64{}}
	runs := map[string]int{}
	for _, r := range results {
		s.Runs++
		s.CostUSD += r.CostUSD
		runs[r.Task]++
		if r.Pass {
			s.Passed++
			s.ByTask[r.Task]++
		}
	}
	for t, n := range runs {
		s.ByTask[t] /= float64(n)
	}
	if s.Runs > 0 {
		s.PassRate = float64(s.Passed) / float64(s.Runs)
	}
	return s
}

// WriteResults saves results as JSONL.
func WriteResults(path string, results []Result) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	for _, r := range results {
		if err := enc.Encode(r); err != nil {
			f.Close()
			return err
		}
	}
	return f.Close()
}
