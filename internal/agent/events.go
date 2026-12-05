package agent

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

// EventKind names what happened in the loop.
type EventKind string

const (
	EventRunStart   EventKind = "run_start"
	EventUser       EventKind = "user"
	EventModelStart EventKind = "model_start"
	EventDelta      EventKind = "delta" // streamed text; Fields["kind"] is text or thinking
	EventModelEnd   EventKind = "model_end"
	EventAssistant  EventKind = "assistant"
	EventToolStart  EventKind = "tool_start"
	EventToolEnd    EventKind = "tool_end"
	EventEdit       EventKind = "transcript_edit"
	EventNote       EventKind = "note"
	EventError      EventKind = "error"
	EventRunEnd     EventKind = "run_end"
)

// Event is one thing that happened. Displays, the journal and tracers all read the same events.
type Event struct {
	Kind   EventKind
	Time   time.Time
	Turn   int
	Text   string
	Fields map[string]any
}

// Observer receives every event of a session. It must not block the loop for long.
type Observer interface {
	Observe(Event)
}

// ObserverFunc adapts a function to Observer.
type ObserverFunc func(Event)

func (f ObserverFunc) Observe(e Event) { f(e) }

// Journal appends every event but streamed deltas to log/journal.jsonl: the record replay and evals read.
type Journal struct {
	mu sync.Mutex
	f  *os.File
}

func OpenJournal(path string) (*Journal, error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	return &Journal{f: f}, nil
}

func (j *Journal) Observe(e Event) {
	if e.Kind == EventDelta {
		return
	}
	rec := map[string]any{"kind": e.Kind, "t": e.Time.Format(time.RFC3339Nano), "turn": e.Turn}
	if e.Text != "" {
		rec["text"] = e.Text
	}
	for k, v := range e.Fields {
		rec[k] = v
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	_, _ = j.f.Write(append(line, '\n')) // a lost journal line must not stop the run
}

func (j *Journal) Close() error { return j.f.Close() }
