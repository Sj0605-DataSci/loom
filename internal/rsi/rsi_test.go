package rsi

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Sj0605-DataSci/loom/internal/eval"
)

func results(pass map[string]bool, protected ...string) []eval.Result {
	var out []eval.Result
	for task, p := range pass {
		out = append(out, eval.Result{Task: task, Pass: p, Protected: slices.Contains(protected, task)})
	}
	return out
}

func TestGateFailsClosed(t *testing.T) {
	g := Gate{}
	inc := results(map[string]bool{"a": true, "b": false, "c": false}, "a")
	for _, tc := range []struct {
		name    string
		cand    []eval.Result
		promote bool
	}{
		{"better", results(map[string]bool{"a": true, "b": true, "c": false}, "a"), true},
		{"tie", results(map[string]bool{"a": true, "b": false, "c": false}, "a"), false},
		{"protected regressed", results(map[string]bool{"a": false, "b": true, "c": true}, "a"), false},
		{"different tasks", results(map[string]bool{"a": true, "b": true, "d": true}, "a"), false},
	} {
		if d := g.Decide(inc, tc.cand); d.Promote != tc.promote {
			t.Errorf("%s: %+v", tc.name, d)
		}
	}
}

func TestLoopPromotesOnlyWhatScoresBetter(t *testing.T) {
	suite := t.TempDir()
	for _, n := range []string{"t1", "t2"} {
		os.MkdirAll(filepath.Join(suite, n), 0o755)
		os.WriteFile(filepath.Join(suite, n, "task.md"), []byte(n), 0o644)
		os.WriteFile(filepath.Join(suite, n, "check.sh"), []byte(`test -f ok`), 0o644)
	}
	tasks, _ := eval.Load(suite)
	// A prompt "passes" a task when it mentions it: the fake agent writes ok only then.
	run := func(_ context.Context, task eval.Task, work, prompt string) (eval.Outcome, error) {
		if strings.Contains(prompt, task.Name) {
			return eval.Outcome{}, os.WriteFile(filepath.Join(work, "ok"), nil, 0o644)
		}
		return eval.Outcome{}, nil
	}
	proposals := []string{"worse", "t1", "t1 t2"}
	l := &Loop{Tasks: tasks, Run: run, Dir: t.TempDir(), Rounds: 3, AutoPromote: true,
		Options: eval.Options{WorkRoot: t.TempDir()},
		Propose: func(_ context.Context, _ string, _ []eval.Result, round int) (string, error) {
			return proposals[round-1], nil
		}}
	final, err := l.Improve(context.Background(), "base")
	if err != nil || final != "t1 t2" {
		t.Fatalf("final %q err %v", final, err)
	}
	ledger, _ := os.ReadFile(filepath.Join(l.Dir, "ledger.jsonl"))
	if n := strings.Count(string(ledger), "\n"); n != 3 {
		t.Fatalf("ledger has %d entries", n)
	}
}
