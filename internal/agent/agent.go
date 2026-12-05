// Package agent is the loop: send the transcript, run the tool calls, append the results, repeat until the model
// replies without a tool call. Strategy, tools built from bash, and what stays in context are the model's to decide.
//
// A session lives in a directory (see Store):
//
//	prompt.md         system prompt, loaded once at start
//	config.json       settings
//	transcript.json   what is sent to the model, rewritten after every turn. An edited file replaces the in-memory
//	                  transcript before the next call; if the API rejects the edit, the last accepted one comes back
//	meta.json         identity and meter
//	log/              journal.jsonl (every event), outputs/ (full tool outputs), manifest.json
package agent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Sj0605-DataSci/loom/internal/provider"
)

// Status is how a run ended.
type Status string

const (
	StatusDone        Status = "done"
	StatusInterrupted Status = "interrupted"
	StatusMaxTurns    Status = "stopped_max_turns"
	StatusMaxCost     Status = "stopped_max_cost"
	StatusRefusal     Status = "stopped_refusal"
	StatusError       Status = "error"
)

// Deps is what an Agent is built from. Everything it talks to comes in here, so tests and other front ends can
// substitute any part.
type Deps struct {
	Store     *Store
	Config    Config
	Provider  provider.Provider
	Tools     Toolset
	Prompt    string // the system prompt; {transcript_path} and {image_part} are filled in
	Observers []Observer
}

type Agent struct {
	Cfg  Config
	Meta Meta

	store     *Store
	prov      provider.Provider
	tools     Toolset
	observers []Observer
	prompt    string

	items    []provider.Item
	saved    Transcript      // what this process last wrote
	lastGood []provider.Item // the last transcript the API accepted
	edited   bool            // items hold an edit the API has not yet accepted
	notes    []string
}

// LoadConfig returns the session's config.json, or writes def there for a new session.
func LoadConfig(s *Store, def Config) (Config, error) {
	cfg := def
	found, err := s.Load("config.json", &cfg)
	if err != nil {
		return def, err
	}
	if !found {
		err = s.Save("config.json", def)
	}
	return cfg, err
}

func New(d Deps) (*Agent, error) {
	if err := d.Config.Validate(); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	prompt, err := d.Store.ReadOrCreate("prompt.md", d.Prompt)
	if err != nil {
		return nil, err
	}
	a := &Agent{Cfg: d.Config, store: d.Store, prov: d.Provider, tools: d.Tools, observers: d.Observers,
		prompt: fillPrompt(prompt, d.Store.TranscriptPath())}
	if _, err := d.Store.Load("meta.json", &a.Meta); err != nil {
		return nil, err
	}
	if a.Meta.ID == "" {
		a.Meta = Meta{ID: idOf(d.Store.Dir), Started: time.Now()}
	}
	t, err := d.Store.ReadTranscript()
	if err != nil {
		return nil, fmt.Errorf("transcript.json: %w", err)
	}
	a.items, a.saved, a.lastGood = t.Items, t, slices.Clone(t.Items)
	return a, nil
}

func fillPrompt(p, transcript string) string {
	return strings.NewReplacer("{transcript_path}", transcript,
		"{image_part}", `{"type": "image", "path": "/abs/path.png"} in a user item's content`).Replace(p)
}

func idOf(dir string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(dir)))[:12]
}

// Empty reports whether the session has no messages yet.
func (a *Agent) Empty() bool { return len(a.items) == 0 }

func (a *Agent) Dir() string { return a.store.Dir }

func (a *Agent) Prompt() string { return a.prompt }

// Submit adds a person's message.
func (a *Agent) Submit(text string) error {
	a.items = append(a.items, provider.Item{Role: "user", Content: []provider.Block{{"type": "text", "text": text}}})
	a.emit(EventUser, text, nil)
	return a.save()
}

// Run calls the model and runs its tools until it replies without a tool call or a limit is reached.
// It returns how the run ended and the model's final reply.
func (a *Agent) Run(ctx context.Context) (status Status, reply string) {
	a.Meta.Start()
	a.emit(EventRunStart, "", map[string]any{"model": a.Cfg.Model, "provider": a.Cfg.Provider})
	defer func() {
		a.Meta.Stop()
		a.Meta.Status = status
		if err := a.finish(); err != nil {
			a.emit(EventError, err.Error(), nil)
		}
		a.emit(EventRunEnd, reply, map[string]any{"status": status, "cost_usd": a.Meta.CostUSD})
	}()
	start := a.Meta.Turn
	for {
		if stop, why := a.limitReached(start); stop != "" {
			return stop, why
		}
		if ctx.Err() != nil {
			return StatusInterrupted, ""
		}
		a.adoptEdits("before the call")
		a.flushNotes()
		a.Meta.Turn++
		resp, err := a.call(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return StatusInterrupted, ""
			}
			if a.revertRejectedEdit(err) {
				continue
			}
			a.emit(EventError, err.Error(), nil)
			return StatusError, err.Error()
		}
		a.edited = false
		a.lastGood = slices.Clone(a.items)
		if resp.StopReason == provider.StopRefusal {
			return StatusRefusal, "the model declined this turn; nothing from that response was kept"
		}
		a.items = append(a.items, provider.Item{Role: "assistant", Content: resp.Content})
		text, calls := a.digest(resp.Content)
		a.runTools(ctx, calls)
		a.adoptEdits("mid-turn") // an edit made through bash during this turn is kept
		if a.Cfg.StatusLine {
			a.notes = append(a.notes, a.Meta.StatusLine(a.Cfg.ContextWindow))
		}
		a.flushNotes()
		if err := a.save(); err != nil {
			return StatusError, err.Error()
		}
		if ctx.Err() != nil {
			return StatusInterrupted, ""
		}
		// A reply cut off by the output limit is not the model's decision to stop: it gets another call.
		if len(calls) == 0 && resp.StopReason != provider.StopMaxTokens {
			return StatusDone, text
		}
	}
}

func (a *Agent) limitReached(start int) (Status, string) {
	switch {
	case a.Cfg.MaxTurns > 0 && a.Meta.Turn-start >= a.Cfg.MaxTurns:
		return StatusMaxTurns, fmt.Sprintf("max_turns=%d reached", a.Cfg.MaxTurns)
	case a.Cfg.MaxCostUSD > 0 && a.Meta.CostUSD >= a.Cfg.MaxCostUSD:
		return StatusMaxCost, fmt.Sprintf("max_cost_usd=%g reached", a.Cfg.MaxCostUSD)
	}
	return "", ""
}

func (a *Agent) call(ctx context.Context) (*provider.Response, error) {
	req := provider.Request{Model: a.Cfg.Model, System: a.prompt, Items: a.items, Tools: a.tools.Specs(),
		MaxTokens: a.Cfg.MaxOutputTokens, Effort: a.Cfg.Effort}
	if a.Cfg.Stream {
		req.OnDelta = func(kind provider.DeltaKind, text string) {
			a.emit(EventDelta, text, map[string]any{"kind": string(kind)})
		}
	}
	a.emit(EventModelStart, "", nil)
	resp, err := a.prov.Call(ctx, req)
	if err != nil {
		return nil, err
	}
	p, known := priceOf(a.Cfg)
	a.Meta.Add(resp.Usage, p, known)
	u := resp.Usage
	a.emit(EventModelEnd, a.Meta.StatusLine(a.Cfg.ContextWindow), map[string]any{
		"input": u.Input, "cache_read": u.CacheRead, "cache_write": u.CacheWrite, "output": u.Output,
		"stop_reason": resp.StopReason, "cost_usd": a.Meta.CostUSD})
	return resp, nil
}

// revertRejectedEdit puts back the last accepted transcript when the API refused one the model edited, and tells
// the model. Models that check their earlier thinking (preserved thinking) can reject edits to history.
func (a *Agent) revertRejectedEdit(err error) bool {
	var apiErr *provider.APIError
	if !a.edited || !errors.As(err, &apiErr) || (apiErr.Status != 400 && apiErr.Status != 422) {
		return false
	}
	body := apiErr.Body
	if len(body) > 1500 {
		body = body[:1500]
	}
	a.items, a.edited = slices.Clone(a.lastGood), false
	a.notes = append(a.notes, "[harness] the API rejected your edited transcript; the last accepted transcript "+
		"was restored. Error: "+body)
	a.emit(EventNote, "transcript edit rejected; reverted", map[string]any{"error": body})
	return a.save() == nil
}

// digest reports the model's text and collects its tool calls.
func (a *Agent) digest(content []provider.Block) (text string, calls []provider.Block) {
	var texts []string
	for _, b := range content {
		switch b["type"] {
		case "text":
			if t, _ := b["text"].(string); strings.TrimSpace(t) != "" {
				texts = append(texts, t)
				a.emit(EventAssistant, t, nil)
			}
		case "tool_use":
			calls = append(calls, b)
		}
	}
	return strings.Join(texts, "\n"), calls
}

// runTools runs the calls in order. Every call gets a result, even after an interrupt, so the transcript stays
// valid for the next request.
func (a *Agent) runTools(ctx context.Context, calls []provider.Block) {
	if len(calls) == 0 {
		return
	}
	results := make([]provider.Block, 0, len(calls))
	for i, c := range calls {
		name, _ := c["name"].(string)
		input, _ := c["input"].(map[string]any)
		out := "[not run: interrupted by the person]"
		if ctx.Err() == nil {
			a.Meta.ToolCalls++
			call := Call{Input: input, Turn: a.Meta.Turn, Index: i + 1, Output: a.store.OutputPath(a.Meta.Turn, i+1)}
			a.emit(EventToolStart, "", map[string]any{"name": name, "input": input, "output": call.Output})
			t0 := time.Now()
			out = a.tools.Run(ctx, name, call)
			a.emit(EventToolEnd, out, map[string]any{"name": name, "duration_s": time.Since(t0).Seconds()})
		}
		results = append(results, provider.Block{"type": "tool_result", "tool_use_id": c["id"], "content": out})
	}
	a.items = append(a.items, provider.Item{Role: "user", Content: results})
}

// flushNotes sends harness notes as text in a user item, merged into the last one when that is a user item so
// roles keep alternating.
func (a *Agent) flushNotes() {
	if len(a.notes) == 0 {
		return
	}
	b := provider.Block{"type": "text", "text": strings.Join(a.notes, "\n")}
	a.notes = nil
	if n := len(a.items); n > 0 && a.items[n-1].Role == "user" {
		a.items[n-1].Content = append(a.items[n-1].Content, b)
		return
	}
	a.items = append(a.items, provider.Item{Role: "user", Content: []provider.Block{b}})
}

// adoptEdits takes up a transcript.json the model or the person changed. Items appended since it was last written
// are kept after the edited ones.
func (a *Agent) adoptEdits(when string) {
	t, err := a.store.ReadTranscript()
	if t.Sum == a.saved.Sum || t.Raw == nil {
		return
	}
	if err != nil {
		a.notes = append(a.notes, fmt.Sprintf("[harness] transcript.json was edited but could not be loaded (%v); "+
			"the previous transcript is used.", err))
		a.saved.Sum = t.Sum
		return
	}
	before := len(a.saved.Items)
	tail := a.items[min(before, len(a.items)):]
	a.items = append(slices.Clone(t.Items), tail...)
	a.saved, a.edited = t, true
	a.Meta.Edits++
	a.notes = append(a.notes, fmt.Sprintf("[harness] loaded your edited transcript.json (%d -> %d items).",
		before, len(t.Items)))
	a.emit(EventEdit, "", map[string]any{"when": when, "before": before, "after": len(t.Items), "bytes": len(t.Raw)})
}

func (a *Agent) save() error {
	t, err := a.store.WriteTranscript(a.items)
	if err != nil {
		return fmt.Errorf("saving transcript: %w", err)
	}
	a.saved = t
	return a.store.Save("meta.json", a.Meta)
}

// finish saves the session and its manifest: one record per session that evals and reports read without
// replaying the journal.
func (a *Agent) finish() error {
	if err := a.save(); err != nil {
		return err
	}
	return a.store.Save("log/manifest.json", Manifest{
		Session: a.Meta.ID, Dir: a.store.Dir, Model: a.Cfg.Model, Provider: a.Cfg.Provider, Workdir: a.Cfg.Workdir,
		PromptSHA: fmt.Sprintf("%x", sha256.Sum256([]byte(a.prompt))), Status: a.Meta.Status, Meter: a.Meta.Meter,
		Updated: time.Now(),
	})
}

// Manifest is log/manifest.json.
type Manifest struct {
	Session   string    `json:"session"`
	Dir       string    `json:"dir"`
	Model     string    `json:"model"`
	Provider  string    `json:"provider"`
	Workdir   string    `json:"workdir"`
	PromptSHA string    `json:"prompt_sha256"`
	Status    Status    `json:"status"`
	Updated   time.Time `json:"updated"`
	Meter
}

func (a *Agent) emit(kind EventKind, text string, fields map[string]any) {
	e := Event{Kind: kind, Time: time.Now(), Turn: a.Meta.Turn, Text: text, Fields: fields}
	for _, o := range a.observers {
		o.Observe(e)
	}
}
