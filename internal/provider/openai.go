package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// OpenAIChat speaks Chat Completions: OpenAI, Ollama, vLLM, LiteLLM, OpenRouter and most local servers.
type OpenAIChat struct{ Base, Key string }

func (o *OpenAIChat) Call(ctx context.Context, req Request) (*Response, error) {
	msgs := []map[string]any{{"role": "system", "content": req.System}}
	for _, it := range req.Items {
		msgs = append(msgs, o.messages(it)...)
	}
	tools := make([]map[string]any, 0, len(req.Tools))
	for _, t := range req.Tools {
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{
			"name": t.Name, "description": t.Description, "parameters": t.Schema}})
	}
	body := map[string]any{"model": req.Model, "messages": msgs, "tools": tools}
	if req.MaxTokens > 0 {
		body["max_completion_tokens"] = req.MaxTokens
	}
	if req.Effort != "" {
		body["reasoning_effort"] = req.Effort
	}
	headers := map[string]string{}
	if o.Key != "" {
		headers["authorization"] = "Bearer " + o.Key
	}
	data, err := post(ctx, strings.TrimRight(o.Base, "/")+"/chat/completions", headers, body)
	if err != nil {
		return nil, err
	}
	var r struct {
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				Refusal   string `json:"refusal"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
			Details    struct {
				Cached int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}
	if len(r.Choices) == 0 {
		return nil, fmt.Errorf("response has no choices: %s", truncate(string(data), 500))
	}
	c := r.Choices[0]
	out := &Response{Usage: Usage{Input: r.Usage.Prompt - r.Usage.Details.Cached, CacheRead: r.Usage.Details.Cached,
		Output: r.Usage.Completion}}
	if c.Message.Content != "" {
		out.Content = append(out.Content, Block{"type": "text", "text": c.Message.Content})
	}
	for _, tc := range c.Message.ToolCalls {
		var input any = map[string]any{}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &input); err != nil {
			input = map[string]any{"_invalid_json": tc.Function.Arguments}
		}
		out.Content = append(out.Content, Block{"type": "tool_use", "id": tc.ID, "name": tc.Function.Name, "input": input})
	}
	switch {
	case c.Message.Refusal != "":
		out.StopReason = "refusal"
	case c.FinishReason == "length":
		out.StopReason = "max_tokens"
	case len(c.Message.ToolCalls) > 0:
		out.StopReason = "tool_use"
	default:
		out.StopReason = "end_turn"
	}
	return out, nil
}

// messages turns one canonical item into Chat Completions messages: tool results become role "tool" messages.
func (o *OpenAIChat) messages(it Item) []map[string]any {
	var out []map[string]any
	if it.Role == "assistant" {
		var text []string
		var calls []map[string]any
		for _, b := range it.Content {
			switch str(b["type"]) {
			case "text":
				text = append(text, str(b["text"]))
			case "tool_use":
				args, _ := json.Marshal(b["input"])
				calls = append(calls, map[string]any{"id": str(b["id"]), "type": "function",
					"function": map[string]any{"name": str(b["name"]), "arguments": string(args)}})
			}
		}
		m := map[string]any{"role": "assistant", "content": strings.Join(text, "\n")}
		if len(calls) > 0 {
			m["tool_calls"] = calls
		}
		return []map[string]any{m}
	}
	var parts []map[string]any
	for _, b := range it.Content {
		switch str(b["type"]) {
		case "tool_result":
			out = append(out, map[string]any{"role": "tool", "tool_call_id": str(b["tool_use_id"]),
				"content": resultText(b["content"])})
		case "text":
			parts = append(parts, map[string]any{"type": "text", "text": str(b["text"])})
		case "image":
			mt, data, err := imageSource(b)
			if err != nil {
				parts = append(parts, map[string]any{"type": "text", "text": "[image could not be read: " + err.Error() + "]"})
				continue
			}
			parts = append(parts, map[string]any{"type": "image_url",
				"image_url": map[string]any{"url": "data:" + mt + ";base64," + data}})
		}
	}
	if len(parts) > 0 {
		out = append(out, map[string]any{"role": "user", "content": parts})
	}
	return out
}

func resultText(c any) string {
	switch v := c.(type) {
	case string:
		return v
	case []any:
		var s []string
		for _, p := range v {
			if pb, ok := p.(map[string]any); ok && str(pb["type"]) == "text" {
				s = append(s, str(pb["text"]))
			}
		}
		return strings.Join(s, "\n")
	}
	return ""
}
