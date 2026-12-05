package provider

import (
	"context"
	"encoding/json"
	"fmt"
)

type Anthropic struct{ Base, Key string }

func (a *Anthropic) Call(ctx context.Context, req Request) (*Response, error) {
	msgs := make([]map[string]any, 0, len(req.Items))
	for _, it := range req.Items {
		blocks := make([]Block, 0, len(it.Content))
		for _, b := range it.Content {
			blocks = append(blocks, a.block(b))
		}
		if len(blocks) > 0 {
			msgs = append(msgs, map[string]any{"role": it.Role, "content": blocks})
		}
	}
	// One cache breakpoint on the newest block: every turn re-reads the whole prefix from cache.
	if n := len(msgs); n > 0 {
		blocks := msgs[n-1]["content"].([]Block)
		last := Block{}
		for k, v := range blocks[len(blocks)-1] {
			last[k] = v
		}
		last["cache_control"] = map[string]any{"type": "ephemeral"}
		blocks[len(blocks)-1] = last
	}
	tools := make([]map[string]any, 0, len(req.Tools))
	for _, t := range req.Tools {
		tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.Schema})
	}
	max := req.MaxTokens
	if max == 0 {
		max = 32000
	}
	body := map[string]any{
		"model":      req.Model,
		"max_tokens": max,
		"system":     []Block{{"type": "text", "text": req.System, "cache_control": map[string]any{"type": "ephemeral"}}},
		"messages":   msgs,
		"tools":      tools,
	}
	if req.Effort != "" {
		body["thinking"] = map[string]any{"type": "adaptive"}
		body["output_config"] = map[string]any{"effort": req.Effort}
	}
	data, err := post(ctx, a.Base+"/messages", map[string]string{
		"x-api-key": a.Key, "anthropic-version": "2023-06-01",
	}, body)
	if err != nil {
		return nil, err
	}
	var r struct {
		Content    []Block `json:"content"`
		StopReason string  `json:"stop_reason"`
		Usage      struct {
			In    int `json:"input_tokens"`
			Read  int `json:"cache_read_input_tokens"`
			Write int `json:"cache_creation_input_tokens"`
			Out   int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}
	return &Response{Content: r.Content, StopReason: r.StopReason,
		Usage: Usage{Input: r.Usage.In, CacheRead: r.Usage.Read, CacheWrite: r.Usage.Write, Output: r.Usage.Out}}, nil
}

func (a *Anthropic) block(b Block) Block {
	if str(b["type"]) == "image" {
		mt, data, err := imageSource(b)
		if err != nil {
			return Block{"type": "text", "text": "[image could not be read: " + err.Error() + "]"}
		}
		return Block{"type": "image", "source": map[string]any{"type": "base64", "media_type": mt, "data": data}}
	}
	if str(b["type"]) == "tool_result" {
		out := Block{}
		for k, v := range b {
			out[k] = v
		}
		if parts, ok := b["content"].([]any); ok {
			conv := make([]Block, 0, len(parts))
			for _, p := range parts {
				if pb, ok := p.(map[string]any); ok {
					conv = append(conv, a.block(pb))
				}
			}
			out["content"] = conv
		}
		return out
	}
	return b
}
