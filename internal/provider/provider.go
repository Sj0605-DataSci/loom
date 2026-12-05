// Package provider sends a transcript to a model API.
//
// The transcript has one format, the one on disk that the model edits: Anthropic-style messages
// ({"role", "content": [blocks]}). Each API adapter translates from it and back.
package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Block is one content block. It stays a map so fields an API adds (thinking signatures, reasoning items) survive a
// round trip through the model's edits.
type Block = map[string]any

// Item is one message of the transcript.
type Item struct {
	Role    string  `json:"role"`
	Content []Block `json:"content"`
}

// Tool is a tool's declaration as the model sees it.
type Tool struct {
	Name        string
	Description string
	Schema      map[string]any
}

// DeltaKind says what a streamed fragment is.
type DeltaKind string

const (
	DeltaText     DeltaKind = "text"
	DeltaThinking DeltaKind = "thinking"
)

type Request struct {
	Model     string
	System    string
	Items     []Item
	Tools     []Tool
	MaxTokens int    // 0 = the adapter's default
	Effort    string // reasoning effort; empty = the API's default
	// OnDelta, when set, asks for a streamed response and receives its text as it arrives. The Response is the same
	// either way.
	OnDelta func(kind DeltaKind, text string)
}

type Usage struct {
	Input, CacheRead, CacheWrite, Output int
}

// Context is the size of the prompt the model just read.
func (u Usage) Context() int { return u.Input + u.CacheRead + u.CacheWrite }

type StopReason string

const (
	StopEndTurn   StopReason = "end_turn"
	StopToolUse   StopReason = "tool_use"
	StopMaxTokens StopReason = "max_tokens"
	StopRefusal   StopReason = "refusal"
)

type Response struct {
	Content    []Block // canonical blocks: text, tool_use, thinking, openai_reasoning
	StopReason StopReason
	Usage      Usage
}

// Provider is what the agent loop needs from a model API.
type Provider interface {
	Call(ctx context.Context, req Request) (*Response, error)
}

// API names a wire format.
type API string

const (
	APIAnthropic       API = "anthropic"
	APIOpenAIChat      API = "openai-chat"      // Chat Completions: OpenAI and every OpenAI-compatible server
	APIOpenAIResponses API = "openai-responses" // OpenAI's Responses API
)

// Preset is a named endpoint: an API, its default base URL and the environment variable holding its key.
type Preset struct {
	API    API
	Base   string
	KeyEnv string // empty = no key (local servers)
}

// Presets are the providers loom knows by name. Open-weight models run through ollama, vllm, llamacpp (llama.cpp's
// server, e.g. a GGUF exported by Unsloth), hf (Hugging Face Inference Providers) or openrouter.
var Presets = map[string]Preset{
	"anthropic":        {APIAnthropic, "https://api.anthropic.com/v1", "ANTHROPIC_API_KEY"},
	"openai":           {APIOpenAIResponses, "https://api.openai.com/v1", "OPENAI_API_KEY"},
	"openai-chat":      {APIOpenAIChat, "https://api.openai.com/v1", "OPENAI_API_KEY"},
	"ollama":           {APIOpenAIChat, "http://localhost:11434/v1", ""},
	"vllm":             {APIOpenAIChat, "http://localhost:8000/v1", ""},
	"llamacpp":         {APIOpenAIChat, "http://localhost:8080/v1", ""},
	"hf":               {APIOpenAIChat, "https://router.huggingface.co/v1", "HF_TOKEN"},
	"openrouter":       {APIOpenAIChat, "https://openrouter.ai/api/v1", "OPENROUTER_API_KEY"},
	"openai-responses": {APIOpenAIResponses, "https://api.openai.com/v1", "OPENAI_API_KEY"},
}

// Resolve splits a model spec into a preset name and the model the API is asked for. "ollama/qwen3:32b" and
// "hf/Qwen/Qwen3-Coder-480B-A35B-Instruct" name their preset; a bare name is Claude on Anthropic, GPT on OpenAI.
func Resolve(spec string) (preset, model string) {
	if p, m, ok := strings.Cut(spec, "/"); ok {
		if _, known := Presets[p]; known {
			return p, m
		}
	}
	switch {
	case strings.HasPrefix(spec, "claude"):
		return "anthropic", spec
	case strings.HasPrefix(spec, "gpt-"), len(spec) > 1 && spec[0] == 'o' && spec[1] >= '0' && spec[1] <= '9':
		return "openai", spec
	}
	return "ollama", spec
}

// Options configure New beyond the preset.
type Options struct {
	Base    string // overrides the preset's base URL
	Key     string
	Timeout time.Duration // per request; 0 = 30 minutes (thinking models take long turns)
	// Fallbacks asks Anthropic to re-serve a refused request on another model (server-side refusal fallback).
	Fallbacks bool
}

// New builds the adapter for a preset.
func New(preset string, o Options) (Provider, error) {
	p, ok := Presets[preset]
	if !ok {
		return nil, fmt.Errorf("unknown provider %q (known: %s)", preset, strings.Join(presetNames(), ", "))
	}
	timeout := o.Timeout
	if timeout == 0 {
		timeout = 30 * time.Minute
	}
	h := &httpClient{client: &http.Client{Timeout: timeout}, maxAttempts: 6}
	base := strings.TrimRight(or(o.Base, p.Base), "/")
	switch p.API {
	case APIAnthropic:
		return &anthropic{http: h, base: base, key: o.Key, fallbacks: o.Fallbacks}, nil
	case APIOpenAIChat:
		return &openAIChat{http: h, base: base, key: o.Key}, nil
	case APIOpenAIResponses:
		return &openAIResponses{http: h, base: base, key: o.Key}, nil
	}
	return nil, fmt.Errorf("preset %q has unknown API %q", preset, p.API)
}

func presetNames() []string {
	out := make([]string, 0, len(Presets))
	for k := range Presets {
		out = append(out, k)
	}
	return out
}

func bearer(key string) map[string]string {
	if key == "" {
		return map[string]string{}
	}
	return map[string]string{"Authorization": "Bearer " + key}
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func orInt(n, def int) int {
	if n == 0 {
		return def
	}
	return n
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// foreign reports whether a block belongs to another API and must not be sent to this one: thinking blocks only
// verify with Anthropic, reasoning items only with OpenAI. They stay in the transcript for a switch back.
func foreign(b Block, api API) bool {
	switch str(b["type"]) {
	case "thinking", "redacted_thinking":
		return api != APIAnthropic
	case "openai_reasoning":
		return api != APIOpenAIResponses
	}
	return false
}

// InvalidJSONKey marks tool input whose arguments were not valid JSON; the raw text is its value.
const InvalidJSONKey = "_invalid_json"
