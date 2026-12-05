package eval

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func writeTask(t *testing.T, suite, name, check string, protected bool) {
	t.Helper()
	dir := filepath.Join(suite, name)
	os.MkdirAll(filepath.Join(dir, "files"), 0o755)
	os.WriteFile(filepath.Join(dir, "task.md"), []byte("write answer.txt"), 0o644)
	os.WriteFile(filepath.Join(dir, "check.sh"), []byte(check), 0o644)
	os.WriteFile(filepath.Join(dir, "files", "input.txt"), []byte("42"), 0o644)
	if protected {
		os.WriteFile(filepath.Join(dir, "task.json"), []byte(`{"protected": true}`), 0o644)
	}
}

func TestSuiteRunsAndChecks(t *testing.T) {
	suite := t.TempDir()
	writeTask(t, suite, "copy", `test "$(cat answer.txt)" = "$(cat input.txt)"`, true)
	writeTask(t, suite, "impossible", `exit 1`, false)
	tasks, err := Load(suite)
	if err != nil {
		t.Fatal(err)
	}
	// a fake agent: copies the input, as a correct model would
	runner := func(_ context.Context, _ Task, work, prompt string) (Outcome, error) {
		if prompt != "P" {
			t.Errorf("prompt %q", prompt)
		}
		raw, _ := os.ReadFile(filepath.Join(work, "input.txt"))
		return Outcome{Status: "done", CostUSD: 0.5}, os.WriteFile(filepath.Join(work, "answer.txt"), raw, 0o644)
	}
	results := Run(context.Background(), tasks, "P", runner, Options{Parallel: 2, Repeats: 2, WorkRoot: t.TempDir()})
	s := Summarize(results)
	if s.Runs != 4 || s.Passed != 2 || s.ByTask["copy"] != 1 || s.ByTask["impossible"] != 0 || s.CostUSD != 2 {
		t.Fatalf("%+v", s)
	}
	if !results[0].Protected {
		t.Fatal("protected flag lost")
	}
}
