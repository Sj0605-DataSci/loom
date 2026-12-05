package tools

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/Sj0605-DataSci/loom/internal/agent"
	"github.com/Sj0605-DataSci/loom/internal/provider"
	"github.com/Sj0605-DataSci/loom/internal/workspace"
)

// Example is one training example: a whole session in Chat Completions form, the shape Unsloth's and TRL's chat
// templates take ({"messages": [...], "tools": [...]}).
type Example struct {
	Messages []map[string]any `json:"messages"`
	Tools    []map[string]any `json:"tools"`
	Meta     map[string]any   `json:"meta"`
}

func runTraces(env Env, args []string) error {
	fs := flag.NewFlagSet("traces", flag.ContinueOnError)
	out := fs.String("out", "", "file to write (default stdout)")
	status := fs.String("status", "done", "only sessions that ended with this status; empty = all")
	model := fs.String("model", "", "only sessions of this model")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	w := env.Stdout
	if *out != "" {
		f, err := os.Create(*out)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}
	n, err := ExportTraces(w, workspace.Sessions(), func(m agent.Manifest) bool {
		return (*status == "" || string(m.Status) == *status) && (*model == "" || m.Model == *model)
	})
	fmt.Fprintf(env.Stderr, "exported %d sessions\n", n)
	return err
}

// ExportTraces writes one Example per session that keep accepts.
func ExportTraces(w io.Writer, dirs []string, keep func(agent.Manifest) bool) (int, error) {
	enc := json.NewEncoder(w)
	tools := provider.ChatTools([]provider.Tool{(&agent.Bash{}).Spec()})
	n := 0
	for _, dir := range dirs {
		s := &agent.Store{Dir: dir}
		var m agent.Manifest
		if ok, err := s.Load("log/manifest.json", &m); !ok || err != nil || !keep(m) {
			continue
		}
		t, err := s.ReadTranscript()
		if err != nil || len(t.Items) == 0 {
			continue
		}
		prompt, err := os.ReadFile(s.Path("prompt.md"))
		if err != nil {
			continue
		}
		ex := Example{Messages: provider.ChatMessages(string(prompt), t.Items), Tools: tools,
			Meta: map[string]any{"session": m.Session, "model": m.Model, "turns": m.Turn, "cost_usd": m.CostUSD}}
		if err := enc.Encode(ex); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
