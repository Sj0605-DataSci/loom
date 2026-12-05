package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
)

type anthropic struct {
	http      *httpClient
	base, key string
	fallbacks bool
}

var ephemeral = map[string]any{"type": "ephemeral"}

type anthropicUsage struct {
	Input      int `json:"input_tokens"`
	CacheRead  int `json:"cache_read_input_tokens"`
	CacheWrite int `json:"cache_creation_input_tokens"`
	Output     int `json:"output_tokens"`
}

func (u anthropicUsage) usage() Usage {
	return Usage(u)
}

func (a *anthropic) Call(ctx context.Context, req Request) (*Response, error) {
	stream := req.OnDelta != nil
	body := map[string]any{
		"model":    req.Model,
		"system":   []Block{{"type": "text", "text": req.System, "cache_control": ephemeral}},
		"messages": a.messages(req.Items),
		"tools":    a.tools(req.Tools),
		// Adaptive thinking: the model decides when and how much to think; effort sets how deep. Opus 5.5 and
		// later always think, and reject any other thinking setting.
		"thinking": map[string]any{"type": "adaptive", "display": "summarized"},
	}
	// Streaming has no HTTP timeout to fear, so the model gets room; a single response is kept under it.
	body["max_tokens"] = orInt(req.MaxTokens, map[bool]int{true: 64000, false: 16000}[stream])
	if req.Effort != "" {
		body["output_config"] = map[string]any{"effort": req.Effort}
	}
	headers := map[string]string{"x-api-key": a.key, "anthropic-version": "2023-06-01"}
	if a.fallbacks && fallbackModel(req.Model) {
		headers["anthropic-beta"] = "server-side-fallback-2026-07-01"
		body["fallbacks"] = "default"
	}
	url := a.base + "/messages"
	if !stream {
		var r struct {
			Content    []Block        `json:"content"`
			StopReason StopReason     `json:"stop_reason"`
			Usage      anthropicUsage `json:"usage"`
		}
		if err := a.http.postJSON(ctx, url, headers, body, &r); err != nil {
			return nil, err
		}
		return &Response{Content: r.Content, StopReason: r.StopReason, Usage: r.Usage.usage()}, nil
	}
	body["stream"] = true
	acc := &anthropicStream{onDelta: req.OnDelta}
	if err := a.http.postSSE(ctx, url, headers, body, acc.event); err != nil {
		return nil, err
	}
	return acc.response()
}

// anthropicStream assembles a Messages stream into the same Response a non-streamed call returns.
type anthropicStream struct {
	onDelta func(DeltaKind, string)
	blocks  []Block
	partial map[int]*strings.Builder // tool input JSON as it streams
	stop    StopReason
	usage   anthropicUsage
	done    bool
}

func (s *anthropicStream) event(event string, data []byte) error {
	var e struct {
		Type         string                         `json:"type"`
		Index        int                            `json:"index"`
		Message      struct{ Usage anthropicUsage } `json:"message"`
		ContentBlock Block                          `json:"content_block"`
		Delta        map[string]any                 `json:"delta"`
		Usage        anthropicUsage                 `json:"usage"`
		Error        struct{ Type, Message string } `json:"error"`
	}
	if err := json.Unmarshal(data, &e); err != nil {
		return fmt.Errorf("stream event %s: %w", event, err)
	}
	switch e.Type {
	case "message_start":
		s.usage = e.Message.Usage
	case "content_block_start":
		for len(s.blocks) <= e.Index {
			s.blocks = append(s.blocks, nil)
		}
		s.blocks[e.Index] = e.ContentBlock
	case "content_block_delta":
		if e.Index >= len(s.blocks) {
			return fmt.Errorf("stream delta for unknown block %d", e.Index)
		}
		s.delta(s.blocks[e.Index], e.Index, e.Delta)
	case "content_block_stop":
		if b, sb := s.blocks[e.Index], s.partial[e.Index]; sb != nil && str(b["type"]) == "tool_use" {
			var input any = map[string]any{}
			if sb.Len() > 0 {
				if err := json.Unmarshal([]byte(sb.String()), &input); err != nil {
					input = map[string]any{InvalidJSONKey: sb.String()}
				}
			}
			b["input"] = input
		}
	case "message_delta":
		if r := str(e.Delta["stop_reason"]); r != "" {
			s.stop = StopReason(r)
		}
		s.usage.Output = e.Usage.Output
	case "message_stop":
		s.done = true
	case "error":
		return &APIError{Status: 529, Body: e.Error.Type + ": " + e.Error.Message}
	}
	return nil
}

func (s *anthropicStream) delta(b Block, index int, d map[string]any) {
	switch str(d["type"]) {
	case "text_delta":
		t := str(d["text"])
		b["text"] = str(b["text"]) + t
		s.onDelta(DeltaText, t)
	case "thinking_delta":
		t := str(d["thinking"])
		b["thinking"] = str(b["thinking"]) + t
		s.onDelta(DeltaThinking, t)
	case "signature_delta":
		b["signature"] = str(b["signature"]) + str(d["signature"])
	case "input_json_delta":
		if s.partial == nil {
			s.partial = map[int]*strings.Builder{}
		}
		if s.partial[index] == nil {
			s.partial[index] = &strings.Builder{}
		}
		s.partial[index].WriteString(str(d["partial_json"]))
	}
}

func (s *anthropicStream) response() (*Response, error) {
	if !s.done {
		return nil, errors.New("stream ended before message_stop")
	}
	return &Response{Content: s.blocks, StopReason: s.stop, Usage: s.usage.usage()}, nil
}

func (a *anthropic) messages(items []Item) []map[string]any {
	msgs := make([]map[string]any, 0, len(items))
	for _, it := range items {
		blocks := make([]Block, 0, len(it.Content))
		for _, b := range it.Content {
			if !foreign(b, APIAnthropic) {
				blocks = append(blocks, a.block(b))
			}
		}
		if len(blocks) > 0 {
			msgs = append(msgs, map[string]any{"role": it.Role, "content": blocks})
		}
	}
	// One cache breakpoint on the newest block: each turn reads the whole earlier prefix from cache.
	if n := len(msgs); n > 0 {
		blocks := msgs[n-1]["content"].([]Block)
		last := maps.Clone(blocks[len(blocks)-1])
		last["cache_control"] = ephemeral
		blocks[len(blocks)-1] = last
	}
	return msgs
}

func (a *anthropic) block(b Block) Block {
	switch str(b["type"]) {
	case "image":
		img, err := resolveImage(b)
		if err != nil {
			return unreadable(err)
		}
		return Block{"type": "image", "source": map[string]any{
			"type": "base64", "media_type": img.MediaType, "data": img.Data}}
	case "tool_result":
		parts, ok := b["content"].([]any)
		if !ok {
			return b
		}
		out := maps.Clone(b)
		conv := make([]Block, 0, len(parts))
		for _, p := range parts {
			if pb, ok := p.(map[string]any); ok {
				conv = append(conv, a.block(pb))
			}
		}
		out["content"] = conv
		return out
	}
	return b
}

func (a *anthropic) tools(ts []Tool) []map[string]any {
	out := make([]map[string]any, len(ts))
	for i, t := range ts {
		out[i] = map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.Schema}
	}
	return out
}

// fallbackModel reports whether server-side refusal fallback is offered for model.
func fallbackModel(model string) bool {
	for _, p := range []string{"claude-fable-5", "claude-mythos-5", "claude-opus-5", "claude-sonnet-5-5"} {
		if strings.HasPrefix(model, p) {
			return true
		}
	}
	return false
}
