package main

import (
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/Sj0605-DataSci/loom/internal/agent"
)

const (
	dim   = "\x1b[2m"
	reset = "\x1b[0m"
)

// terminal shows a session as it runs: streamed text, a dim line per command, failures and the meter.
type terminal struct {
	mu        sync.Mutex
	w         io.Writer
	streaming bool // text has been streamed since the model call started
	thinking  bool
}

func newTerminal(w io.Writer) *terminal { return &terminal{w: w} }

func (t *terminal) Observe(e agent.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch e.Kind {
	case agent.EventModelStart:
		t.streaming, t.thinking = false, false
	case agent.EventDelta:
		t.delta(e)
	case agent.EventAssistant:
		if !t.streaming { // already shown as it streamed
			fmt.Fprintf(t.w, "\n%s\n", e.Text)
		}
	case agent.EventModelEnd:
		t.endThinking()
		if t.streaming {
			fmt.Fprintln(t.w)
		}
	case agent.EventToolStart:
		fmt.Fprintf(t.w, "%s• %s%s\n", dim, describe(e.Fields), reset)
	case agent.EventToolEnd:
		if tail := lastLine(e.Text); !strings.HasPrefix(tail, "[exit 0,") {
			fmt.Fprintf(t.w, "%s  %s%s\n", dim, tail, reset)
		}
	case agent.EventNote, agent.EventError:
		fmt.Fprintf(t.w, "%s[%s] %s%s\n", dim, e.Kind, e.Text, reset)
	case agent.EventRunEnd:
		fmt.Fprintf(t.w, "%s[%v · $%.2f]%s\n", dim, e.Fields["status"], e.Fields["cost_usd"], reset)
	}
}

func (t *terminal) delta(e agent.Event) {
	if e.Fields["kind"] == "thinking" {
		if !t.thinking {
			fmt.Fprint(t.w, dim+"\n")
			t.thinking = true
		}
		fmt.Fprint(t.w, e.Text)
		return
	}
	t.endThinking()
	if !t.streaming {
		fmt.Fprintln(t.w)
		t.streaming = true
	}
	fmt.Fprint(t.w, e.Text)
}

func (t *terminal) endThinking() {
	if t.thinking {
		fmt.Fprint(t.w, reset+"\n")
		t.thinking = false
	}
}

func describe(f map[string]any) string {
	in, _ := f["input"].(map[string]any)
	if d, _ := in["description"].(string); d != "" {
		return d
	}
	c, _ := in["command"].(string)
	c = strings.TrimSpace(c)
	if i := strings.IndexByte(c, '\n'); i >= 0 {
		c = c[:i] + " …"
	}
	if len(c) > 100 {
		c = c[:100] + "…"
	}
	return c
}

func lastLine(s string) string {
	s = strings.TrimRight(s, "\n")
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}
