// Package agent is the loop: send the transcript, run the bash calls, append the results, repeat until the model
// replies without a tool call. Everything else (strategy, tools, memory) is the model's to decide.
//
// A session lives in a directory:
//
//	prompt.md         system prompt, loaded once at start
//	config.json       settings
//	transcript.json   what is sent to the model; rewritten after every turn. An edited file replaces the in-memory
//	                  transcript before the next call (reverted, with the error shown, if the API rejects it)
//	meta.json         meter and counters
//	log/              journal.jsonl (every call/tool/note), outputs/ (full tool outputs), manifest.json, result.md
package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Sj0605-DataSci/loom/internal/provider"
)

type Item = provider.Item
type Block = provider.Block

type Config struct {
	Model              string  `json:"model"`
	Provider           string  `json:"provider"`
	APIBase            string  `json:"api_base"`
	APIKeyEnv          string  `json:"api_key_env"`
	Effort             string  `json:"effort"`
	MaxOutputTokens    int     `json:"max_output_tokens"`
	Workdir            string  `json:"workdir"`
	BashTimeoutS       int     `json:"bash_timeout_s"`
	ToolOutputMaxChars int     `json:"tool_output_max_chars"`
	StatusLine         bool    `json:"status_line"`
	MaxTurns           int     `json:"max_turns"`
	MaxCostUSD         float64 `json:"max_cost_usd"`
	ContextWindow      int     `json:"context_window"`
	Pricing            *Price  `json:"pricing,omitempty"`
}

func DefaultConfig() Config {
	return Config{Model: "claude-opus-5-5", Provider: "anthropic", APIKeyEnv: "ANTHROPIC_API_KEY", Effort: "",
		BashTimeoutS: 120, ToolOutputMaxChars: 40000, StatusLine: true, MaxTurns: 1000, ContextWindow: 1_000_000}
}

// Event is what a display shows: model replies, tool calls, results, notes.
type Event struct {
	Kind string // assistant | tool_start | tool_end | note | usage
	Text string
	Data map[string]any
}

type Agent struct {
	Dir     string
	Cfg     Config
	Meta    Meta
	Items   []Item
	Prompt  string
	OnEvent func(Event)

	prov     provider.Provider
	notes    []string
	savedSHA [32]byte
	savedLen int
	lastGood []byte
	edited   bool
}

// Open loads or creates the session in dir.
func Open(dir string, cfg Config, prompt string) (*Agent, error) {
	for _, d := range []string{dir, filepath.Join(dir, "log", "outputs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	a := &Agent{Dir: dir, Cfg: cfg, OnEvent: func(Event) {}}
	if raw, err := os.ReadFile(a.path("config.json")); err == nil {
		_ = json.Unmarshal(raw, &a.Cfg)
	} else {
		writeJSON(a.path("config.json"), a.Cfg)
	}
	if raw, err := os.ReadFile(a.path("prompt.md")); err == nil {
		prompt = string(raw)
	} else {
		os.WriteFile(a.path("prompt.md"), []byte(prompt), 0o644)
	}
	a.Prompt = strings.ReplaceAll(prompt, "{transcript_path}", a.path("transcript.json"))
	a.Prompt = strings.ReplaceAll(a.Prompt, "{image_part}", `{"type": "image", "path": "/abs/path.png"} in a user item's content`)
	if raw, err := os.ReadFile(a.path("meta.json")); err == nil {
		_ = json.Unmarshal(raw, &a.Meta)
	} else {
		a.Meta = Meta{ID: filepath.Base(dir), Cwd: a.Cfg.Workdir, Started: time.Now()}
	}
	a.Meta.runStart = time.Now()
	a.Meta.Model = a.Cfg.Model
	if raw, err := os.ReadFile(a.path("transcript.json")); err == nil {
		var t struct {
			Items []Item `json:"items"`
		}
		if err := json.Unmarshal(raw, &t); err != nil {
			return nil, fmt.Errorf("transcript.json: %w", err)
		}
		a.Items, a.savedSHA, a.savedLen, a.lastGood = t.Items, sha256.Sum256(raw), len(t.Items), raw
	}
	key := ""
	if a.Cfg.APIKeyEnv != "" {
		key = os.Getenv(a.Cfg.APIKeyEnv)
	}
	p, err := provider.New(a.Cfg.Provider, a.Cfg.APIBase, key)
	if err != nil {
		return nil, err
	}
	a.prov = p
	return a, nil
}

func (a *Agent) path(name string) string { return filepath.Join(a.Dir, name) }

// Submit adds a person's message. The first one of a session carries the context block.
func (a *Agent) Submit(text string) {
	a.Items = append(a.Items, Item{Role: "user", Content: []Block{{"type": "text", "text": text}}})
	a.journal("user", map[string]any{"text": text})
	a.save()
}

// Run calls the model and runs its tools until it replies without a tool call or a limit is reached.
// Returns (status, final reply).
func (a *Agent) Run(ctx context.Context) (string, string) {
	start := a.Meta.Turn
	defer a.finish()
	for {
		if a.Cfg.MaxTurns > 0 && a.Meta.Turn-start >= a.Cfg.MaxTurns {
			return "stopped_max_turns", fmt.Sprintf("max_turns=%d reached", a.Cfg.MaxTurns)
		}
		if a.Cfg.MaxCostUSD > 0 && a.Meta.CostUSD >= a.Cfg.MaxCostUSD {
			return "stopped_max_cost", fmt.Sprintf("max_cost_usd=%g reached", a.Cfg.MaxCostUSD)
		}
		if ctx.Err() != nil {
			return "interrupted", ""
		}
		a.adoptEdits("before the call")
		a.flushNotes()
		a.Meta.Turn++
		resp, err := a.prov.Call(ctx, provider.Request{Model: a.Cfg.Model, System: a.Prompt, Items: a.Items,
			Tools:     []provider.Tool{{Name: "bash", Description: bashDescription, Schema: bashTool}},
			MaxTokens: a.Cfg.MaxOutputTokens, Effort: a.Cfg.Effort})
		if err != nil {
			if ctx.Err() != nil {
				return "interrupted", ""
			}
			var ae *provider.APIError
			// An edit the API refuses is put back to the last accepted transcript, and the model is told.
			if errors.As(err, &ae) && (ae.Status == 400 || ae.Status == 422) && a.edited && a.lastGood != nil {
				var t struct {
					Items []Item `json:"items"`
				}
				if json.Unmarshal(a.lastGood, &t) == nil {
					a.Items, a.edited = t.Items, false
					a.notes = append(a.notes, "[harness] the API rejected your edited transcript; the last accepted "+
						"transcript was restored. Error: "+trim(ae.Body, 1500))
					a.journal("transcript_revert", map[string]any{"error": trim(ae.Body, 1500)})
					a.save()
					continue
				}
			}
			a.journal("error", map[string]any{"error": err.Error()})
			return "error", err.Error()
		}
		a.edited = false
		a.account(resp.Usage)
		if resp.StopReason == "refusal" {
			a.save()
			return "stopped_refusal", "the model declined this turn; nothing from that response was kept"
		}
		a.Items = append(a.Items, Item{Role: "assistant", Content: resp.Content})
		var calls []Block
		for _, b := range resp.Content {
			switch b["type"] {
			case "text":
				if t, _ := b["text"].(string); strings.TrimSpace(t) != "" {
					a.journal("assistant", map[string]any{"text": t})
					a.OnEvent(Event{Kind: "assistant", Text: t})
				}
			case "tool_use":
				calls = append(calls, b)
			}
		}
		var results []Block
		for k, c := range calls {
			input, _ := c["input"].(map[string]any)
			a.Meta.ToolCalls++
			a.journal("tool_call", map[string]any{"name": c["name"], "input": input})
			a.OnEvent(Event{Kind: "tool_start", Data: input})
			var out string
			switch {
			case c["name"] != "bash":
				out = fmt.Sprintf("unknown tool %v", c["name"])
			case input["_invalid_json"] != nil:
				out = "bash: arguments are not valid JSON; the command was not run"
			default:
				out = a.runBash(ctx, input, k+1)
			}
			a.OnEvent(Event{Kind: "tool_end", Text: out})
			results = append(results, Block{"type": "tool_result", "tool_use_id": c["id"], "content": out})
			if ctx.Err() != nil { // the rest of the calls get a result too, so the transcript stays valid
				for _, rest := range calls[k+1:] {
					results = append(results, Block{"type": "tool_result", "tool_use_id": rest["id"],
						"content": "[not run: interrupted by the person]"})
				}
				break
			}
		}
		if len(results) > 0 {
			a.Items = append(a.Items, Item{Role: "user", Content: results})
		}
		a.adoptEdits("mid-turn") // edited through bash during this turn: keep the edit
		if a.Cfg.StatusLine {
			a.notes = append(a.notes, a.Meta.StatusLine(a.Cfg.ContextWindow))
		}
		a.flushNotes()
		a.save()
		if ctx.Err() != nil {
			return "interrupted", ""
		}
		if len(calls) == 0 && resp.StopReason != "max_tokens" {
			for _, b := range resp.Content {
				if b["type"] == "text" {
					t, _ := b["text"].(string)
					return "done", t
				}
			}
			return "done", ""
		}
	}
}

func (a *Agent) account(u provider.Usage) {
	m := &a.Meta
	m.Context = u.Context()
	m.Input += u.Input + u.CacheWrite
	m.Cached += u.CacheRead
	m.Output += u.Output
	p, ok := priceOf(a.Cfg.Model, a.Cfg.Pricing)
	m.CostKnown = ok
	if ok {
		m.CostUSD += (float64(u.Input)*p.In + float64(u.CacheRead)*p.Read + float64(u.CacheWrite)*p.Write +
			float64(u.Output)*p.Out) / 1e6
	}
	a.journal("usage", map[string]any{"input": u.Input, "cache_read": u.CacheRead, "cache_write": u.CacheWrite,
		"output": u.Output, "cost_usd": m.CostUSD})
	a.OnEvent(Event{Kind: "usage", Text: a.Meta.StatusLine(a.Cfg.ContextWindow)})
}

// Notes from the harness go to the model as text in a user item, merged into the last one when that is a user item,
// so the API's role alternation holds.
func (a *Agent) flushNotes() {
	if len(a.notes) == 0 {
		return
	}
	b := Block{"type": "text", "text": strings.Join(a.notes, "\n")}
	a.notes = nil
	if n := len(a.Items); n > 0 && a.Items[n-1].Role == "user" {
		a.Items[n-1].Content = append(a.Items[n-1].Content, b)
	} else {
		a.Items = append(a.Items, Item{Role: "user", Content: []Block{b}})
	}
}

// adoptEdits takes up a transcript.json the model (or the person) changed. Items appended since it was written are
// kept after the edited ones.
func (a *Agent) adoptEdits(when string) {
	raw, err := os.ReadFile(a.path("transcript.json"))
	if err != nil || sha256.Sum256(raw) == a.savedSHA {
		return
	}
	tail := append([]Item(nil), a.Items[min(a.savedLen, len(a.Items)):]...)
	var t struct {
		Items []Item `json:"items"`
	}
	if err := json.Unmarshal(raw, &t); err != nil {
		a.notes = append(a.notes, fmt.Sprintf("[harness] transcript.json was edited but could not be loaded (%v); "+
			"the previous transcript is used.", err))
		a.savedSHA = sha256.Sum256(raw)
		return
	}
	before := a.savedLen
	a.Items = append(t.Items, tail...)
	a.savedSHA, a.savedLen, a.edited = sha256.Sum256(raw), len(t.Items), true
	a.Meta.Edits++
	a.notes = append(a.notes, fmt.Sprintf("[harness] loaded your edited transcript.json (%d -> %d items).", before, len(t.Items)))
	a.journal("transcript_edit", map[string]any{"when": when, "before": before, "after": len(t.Items),
		"bytes": len(raw)})
}

func (a *Agent) save() {
	raw := writeJSON(a.path("transcript.json"), map[string]any{"items": a.Items})
	a.savedSHA, a.savedLen = sha256.Sum256(raw), len(a.Items)
	if !a.edited {
		a.lastGood = raw
	}
	writeJSON(a.path("meta.json"), a.Meta)
}

func (a *Agent) finish() {
	a.Meta.ElapsedPrev = a.Meta.elapsed().Seconds()
	a.Meta.runStart = time.Now()
	a.save()
	// One record per session that a later run, a report or an eval can read without replaying the journal.
	writeJSON(a.path("log/manifest.json"), map[string]any{
		"session": a.Meta.ID, "model": a.Cfg.Model, "provider": a.Cfg.Provider, "workdir": a.Cfg.Workdir,
		"prompt_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(a.Prompt))), "turns": a.Meta.Turn,
		"tool_calls": a.Meta.ToolCalls, "transcript_edits": a.Meta.Edits, "cost_usd": a.Meta.CostUSD,
		"tokens":    map[string]int{"input": a.Meta.Input, "cached": a.Meta.Cached, "output": a.Meta.Output},
		"elapsed_s": a.Meta.ElapsedPrev, "status": a.Meta.Status, "updated": time.Now(),
	})
}

func (a *Agent) journal(kind string, fields map[string]any) {
	fields["kind"], fields["t"], fields["turn"] = kind, time.Now().Format(time.RFC3339Nano), a.Meta.Turn
	line, _ := json.Marshal(fields)
	f, err := os.OpenFile(a.path("log/journal.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(line, '\n'))
}

func writeJSON(path string, v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	enc.Encode(v)
	tmp := path + ".tmp"
	os.WriteFile(tmp, buf.Bytes(), 0o644)
	os.Rename(tmp, path)
	return buf.Bytes()
}

func trim(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
