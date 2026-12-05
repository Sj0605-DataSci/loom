// Package rsi improves the harness by search: propose a change to the system prompt, score it on the eval suite
// against the current one, and keep it only when a fail-closed gate says it is better. It improves what the model
// is given, not the model.
//
// Every round is appended to ledger.jsonl with both prompts' hashes, scores and the decision, so any promotion can
// be traced to the evidence for it, and undone.
package rsi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Sj0605-DataSci/loom/internal/eval"
)

// Gate decides whether a candidate replaces the incumbent. It fails closed: anything missing or unclear keeps the
// incumbent.
type Gate struct {
	MinGain int // extra passing runs the candidate needs; 0 = 1 (a tie keeps the incumbent)
}

type Decision struct {
	Promote bool   `json:"promote"`
	Reason  string `json:"reason"`
}

func (g Gate) Decide(incumbent, candidate []eval.Result) Decision {
	inc, cand := eval.Summarize(incumbent), eval.Summarize(candidate)
	if inc.Runs == 0 || inc.Runs != cand.Runs || !sameTasks(inc.ByTask, cand.ByTask) {
		return Decision{false, fmt.Sprintf("not comparable: incumbent %d runs, candidate %d runs on different tasks",
			inc.Runs, cand.Runs)}
	}
	for _, r := range incumbent {
		if r.Protected && cand.ByTask[r.Task] < inc.ByTask[r.Task] {
			return Decision{false, fmt.Sprintf("protected task %s regressed (%.2f -> %.2f)", r.Task,
				inc.ByTask[r.Task], cand.ByTask[r.Task])}
		}
	}
	gain := cand.Passed - inc.Passed
	if gain < max(g.MinGain, 1) {
		return Decision{false, fmt.Sprintf("no gain: %d -> %d passing runs", inc.Passed, cand.Passed)}
	}
	return Decision{true, fmt.Sprintf("+%d passing runs (%d -> %d of %d), no protected regression", gain,
		inc.Passed, cand.Passed, inc.Runs)}
}

func sameTasks(a, b map[string]float64) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

// Proposer writes a candidate prompt from the current one and the runs it failed.
type Proposer func(ctx context.Context, current string, failures []eval.Result, round int) (string, error)

// Entry is one line of the ledger.
type Entry struct {
	Round      int          `json:"round"`
	Time       time.Time    `json:"time"`
	Incumbent  string       `json:"incumbent_sha256"`
	Candidate  string       `json:"candidate_sha256"`
	CandPath   string       `json:"candidate_path"`
	IncScore   eval.Summary `json:"incumbent"`
	CandScore  eval.Summary `json:"candidate"`
	Decision   Decision     `json:"decision"`
	Applied    bool         `json:"applied"`
	ProposeErr string       `json:"propose_error,omitempty"`
}

type Loop struct {
	Tasks   []eval.Task
	Run     eval.Runner
	Options eval.Options
	Propose Proposer
	Gate    Gate
	Dir     string // candidates and ledger.jsonl
	Rounds  int
	// AutoPromote applies a promoted candidate and keeps searching from it. Off, the loop stops at the first
	// promotion and leaves the candidate for a person to approve.
	AutoPromote bool
	Log         func(string)
}

// Improve runs the loop from incumbent and returns the prompt that ends up current.
func (l *Loop) Improve(ctx context.Context, incumbent string) (string, error) {
	if err := os.MkdirAll(l.Dir, 0o755); err != nil {
		return incumbent, err
	}
	l.logf("scoring the incumbent on %d tasks", len(l.Tasks))
	incRes := eval.Run(ctx, l.Tasks, incumbent, l.Run, l.Options)
	for round := 1; round <= l.Rounds && ctx.Err() == nil; round++ {
		e := Entry{Round: round, Time: time.Now(), Incumbent: sum(incumbent), IncScore: eval.Summarize(incRes)}
		failures := slices.DeleteFunc(slices.Clone(incRes), func(r eval.Result) bool { return r.Pass })
		cand, err := l.Propose(ctx, incumbent, failures, round)
		if err != nil {
			e.ProposeErr = err.Error()
			e.Decision = Decision{false, "no candidate"}
			if err := l.record(e); err != nil {
				return incumbent, err
			}
			continue
		}
		e.Candidate, e.CandPath = sum(cand), filepath.Join(l.Dir, fmt.Sprintf("round-%02d.md", round))
		if err := os.WriteFile(e.CandPath, []byte(cand), 0o644); err != nil {
			return incumbent, err
		}
		l.logf("round %d: scoring candidate %s", round, e.Candidate[:12])
		candRes := eval.Run(ctx, l.Tasks, cand, l.Run, l.Options)
		e.CandScore = eval.Summarize(candRes)
		e.Decision = l.Gate.Decide(incRes, candRes)
		e.Applied = e.Decision.Promote && l.AutoPromote
		if err := l.record(e); err != nil {
			return incumbent, err
		}
		l.logf("round %d: %s", round, e.Decision.Reason)
		if e.Decision.Promote {
			if !l.AutoPromote {
				l.logf("candidate %s awaits approval: %s", e.Candidate[:12], e.CandPath)
				return incumbent, nil
			}
			incumbent, incRes = cand, candRes
		}
	}
	return incumbent, ctx.Err()
}

func (l *Loop) record(e Entry) error {
	f, err := os.OpenFile(filepath.Join(l.Dir, "ledger.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(f).Encode(e); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (l *Loop) logf(format string, args ...any) {
	if l.Log != nil {
		l.Log(fmt.Sprintf(format, args...))
	}
}

func sum(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
