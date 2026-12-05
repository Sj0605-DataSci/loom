package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeAnthropic answers with the scripted responses in order and records every request body.
func fakeAnthropic(t *testing.T, script []map[string]any) (*httptest.Server, *[]map[string]any) {
	var seen []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		seen = append(seen, body)
		if len(seen) > len(script) {
			t.Fatalf("unexpected request %d", len(seen))
		}
		json.NewEncoder(w).Encode(script[len(seen)-1])
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func reply(stop string, usage map[string]any, blocks ...map[string]any) map[string]any {
	return map[string]any{"content": blocks, "stop_reason": stop, "usage": usage}
}

func open(t *testing.T, base string) *Agent {
	cfg := DefaultConfig()
	cfg.APIBase, cfg.APIKeyEnv, cfg.Workdir = base, "", t.TempDir()
	a, err := Open(filepath.Join(t.TempDir(), "s"), cfg, "prompt at {transcript_path}")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestLoopRunsBashAndEnds(t *testing.T) {
	u := map[string]any{"input_tokens": 100, "cache_read_input_tokens": 1000, "output_tokens": 50}
	srv, seen := fakeAnthropic(t, []map[string]any{
		reply("tool_use", u, map[string]any{"type": "tool_use", "id": "c1", "name": "bash",
			"input": map[string]any{"command": "echo hello > out.txt && cat out.txt", "description": "write"}}),
		reply("end_turn", u, map[string]any{"type": "text", "text": "wrote out.txt"}),
	})
	a := open(t, srv.URL)
	a.Submit("task")
	status, final := a.Run(context.Background())
	if status != "done" || final != "wrote out.txt" {
		t.Fatalf("got %s %q", status, final)
	}
	if b, _ := os.ReadFile(filepath.Join(a.Cfg.Workdir, "out.txt")); string(b) != "hello\n" {
		t.Fatalf("command did not run in workdir: %q", b)
	}
	// second request: the tool result and the status line, in one user message after the assistant's
	msgs := (*seen)[1]["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)["content"].([]any)
	res := last[0].(map[string]any)
	if res["type"] != "tool_result" || !strings.Contains(res["content"].(string), "hello\n[exit 0") {
		t.Fatalf("tool result: %v", res)
	}
	if note := last[1].(map[string]any)["text"].(string); !strings.HasPrefix(note, "[harness] turn 1 | context 1,100") {
		t.Fatalf("status line: %q", note)
	}
	if a.Meta.CostUSD <= 0 || !strings.Contains((*seen)[0]["system"].([]any)[0].(map[string]any)["text"].(string),
		"transcript.json") {
		t.Fatalf("cost %v / prompt path not filled", a.Meta.CostUSD)
	}
	if _, err := os.Stat(filepath.Join(a.Dir, "log", "manifest.json")); err != nil {
		t.Fatal(err)
	}
}

// The model shortens its own context through bash; the next request sends the edited transcript.
func TestModelEditsItsTranscript(t *testing.T) {
	u := map[string]any{"input_tokens": 10, "output_tokens": 5}
	edit := `python3 - <<'EOF'
import json,os
p=os.environ["LOOM_SESSION"]+"/transcript.json"
t=json.load(open(p)); t["items"][0]["content"]=[{"type":"text","text":"short task"}]
json.dump(t,open(p,"w"))
EOF`
	srv, seen := fakeAnthropic(t, []map[string]any{
		reply("tool_use", u, map[string]any{"type": "tool_use", "id": "c1", "name": "bash",
			"input": map[string]any{"command": edit, "description": "shorten context"}}),
		reply("end_turn", u, map[string]any{"type": "text", "text": "done"}),
	})
	a := open(t, srv.URL)
	a.Submit(strings.Repeat("long task ", 500))
	if status, _ := a.Run(context.Background()); status != "done" {
		t.Fatal(status)
	}
	first := (*seen)[1]["messages"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)
	if first["text"] != "short task" {
		t.Fatalf("edit not adopted: %.80v", first["text"])
	}
	if a.Meta.Edits != 1 {
		t.Fatalf("edits = %d", a.Meta.Edits)
	}
}

func TestBashTimeoutKillsGroup(t *testing.T) {
	a := open(t, "http://unused")
	out := a.runBash(context.Background(), map[string]any{"command": "sleep 30", "timeout_s": float64(1)}, 1)
	if !strings.Contains(out, "[killed after 1s timeout]") {
		t.Fatal(out)
	}
}
