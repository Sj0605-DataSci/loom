package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sj0605-DataSci/loom/internal/provider"
)

// scripted answers with its responses in order and keeps every request.
type scripted struct {
	t         *testing.T
	responses []*provider.Response
	requests  []provider.Request
}

func (s *scripted) Call(_ context.Context, req provider.Request) (*provider.Response, error) {
	req.Items = append([]provider.Item(nil), req.Items...) // the loop keeps appending to its slice
	s.requests = append(s.requests, req)
	if len(s.requests) > len(s.responses) {
		s.t.Fatalf("unexpected model call %d", len(s.requests))
	}
	return s.responses[len(s.requests)-1], nil
}

func bash(id, cmd string) *provider.Response {
	return &provider.Response{StopReason: provider.StopToolUse, Usage: provider.Usage{Input: 100, CacheRead: 1000, Output: 50},
		Content: []provider.Block{{"type": "tool_use", "id": id, "name": "bash",
			"input": map[string]any{"command": cmd, "description": "test"}}}}
}

func say(text string) *provider.Response {
	return &provider.Response{StopReason: provider.StopEndTurn, Usage: provider.Usage{Input: 10, Output: 5},
		Content: []provider.Block{{"type": "text", "text": text}}}
}

func newAgent(t *testing.T, responses ...*provider.Response) (*Agent, *scripted) {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "session"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.Workdir = t.TempDir()
	cfg.Stream = false
	prov := &scripted{t: t, responses: responses}
	a, err := New(Deps{Store: store, Config: cfg, Provider: prov, Prompt: "context at {transcript_path}",
		Tools: NewToolset(&Bash{Workdir: cfg.Workdir, DefaultTimeout: time.Minute, MaxChars: 1000,
			Env: []string{"LOOM_SESSION=" + store.Dir}})})
	if err != nil {
		t.Fatal(err)
	}
	return a, prov
}

func lastUserBlocks(req provider.Request) []provider.Block {
	return req.Items[len(req.Items)-1].Content
}

func TestRunsBashThenEnds(t *testing.T) {
	a, prov := newAgent(t, bash("c1", "echo hello > out.txt && cat out.txt"), say("wrote out.txt"))
	a.Submit("task")
	status, reply := a.Run(context.Background())
	if status != StatusDone || reply != "wrote out.txt" {
		t.Fatalf("got %s %q", status, reply)
	}
	if b, _ := os.ReadFile(filepath.Join(a.Cfg.Workdir, "out.txt")); string(b) != "hello\n" {
		t.Fatalf("command did not run in the workdir: %q", b)
	}
	blocks := lastUserBlocks(prov.requests[1])
	if out, _ := blocks[0]["content"].(string); !strings.HasPrefix(out, "hello\n[exit 0") {
		t.Fatalf("tool result: %q", out)
	}
	if note, _ := blocks[1]["text"].(string); !strings.HasPrefix(note, "[harness] turn 1 | context 1,100") {
		t.Fatalf("status line: %q", note)
	}
	if !strings.Contains(prov.requests[0].System, a.store.TranscriptPath()) {
		t.Fatal("prompt does not name the transcript")
	}
	if a.Meta.CostUSD <= 0 {
		t.Fatal("no cost for a priced model")
	}
	var m Manifest
	if ok, err := a.store.Load("log/manifest.json", &m); !ok || err != nil || m.Status != StatusDone {
		t.Fatalf("manifest: %v %v %+v", ok, err, m)
	}
}

// The model shortens its own context through bash; the next request sends the edited transcript.
func TestModelEditsItsTranscript(t *testing.T) {
	edit := `python3 -c '
import json,os
p=os.environ["LOOM_SESSION"]+"/transcript.json"
t=json.load(open(p)); t["items"][0]["content"]=[{"type":"text","text":"short task"}]
json.dump(t,open(p,"w"))'`
	a, prov := newAgent(t, bash("c1", edit), say("done"))
	a.Submit(strings.Repeat("long task ", 500))
	if status, _ := a.Run(context.Background()); status != StatusDone {
		t.Fatal(status)
	}
	if first := prov.requests[1].Items[0].Content[0]["text"]; first != "short task" {
		t.Fatalf("edit not adopted: %.60v", first)
	}
	if a.Meta.Edits != 1 {
		t.Fatalf("edits = %d", a.Meta.Edits)
	}
}

func TestInterruptGivesEveryCallAResult(t *testing.T) {
	two := bash("c1", "sleep 30")
	two.Content = append(two.Content, provider.Block{"type": "tool_use", "id": "c2", "name": "bash",
		"input": map[string]any{"command": "echo never"}})
	a, _ := newAgent(t, two)
	a.Submit("task")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if status, _ := a.Run(ctx); status != StatusInterrupted {
		t.Fatal(status)
	}
	results := a.items[len(a.items)-1].Content
	if len(results) < 2 || !strings.Contains(results[1]["content"].(string), "not run") {
		t.Fatalf("results: %v", results)
	}
}

func TestBashTimeoutKillsGroup(t *testing.T) {
	b := &Bash{Workdir: t.TempDir(), DefaultTimeout: time.Minute}
	out := b.Run(context.Background(), Call{Input: map[string]any{"command": "sleep 30 & wait", "timeout_s": 1.0},
		Output: filepath.Join(t.TempDir(), "o.txt")})
	if !strings.Contains(out, "[killed after 1s timeout]") {
		t.Fatal(out)
	}
}

func TestInvalidJSONIsNotRun(t *testing.T) {
	ts := NewToolset(&Bash{})
	out := ts.Run(context.Background(), "bash", Call{Input: map[string]any{provider.InvalidJSONKey: "{bad"}})
	if !strings.Contains(out, "not valid JSON") {
		t.Fatal(out)
	}
}
