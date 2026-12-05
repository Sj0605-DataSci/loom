package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// openAIResponses speaks OpenAI's Responses API. Reasoning items are kept in the transcript as "openai_reasoning"
// blocks (encrypted, since nothing is stored server-side) and sent back so reasoning carries across turns.
type openAIResponses struct {
	http      *httpClient
	base, key string
}

type responsesBody struct {
	Status            string           `json:"status"`
	Output            []map[string]any `json:"output"`
	IncompleteDetails map[string]any   `json:"incomplete_details"`
	Usage             struct {
		Input   int `json:"input_tokens"`
		Output  int `json:"output_tokens"`
		Details struct {
			Cached int `json:"cached_tokens"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
	Error *struct{ Code, Message string } `json:"error"`
}

func (o *openAIResponses) Call(ctx context.Context, req Request) (*Response, error) {
	body := map[string]any{
		"model":        req.Model,
		"instructions": req.System,
		"input":        o.input(req.Items),
		"tools":        o.tools(req.Tools),
		"store":        false,
		"include":      []string{"reasoning.encrypted_content"},
	}
	if req.MaxTokens > 0 {
		body["max_output_tokens"] = req.MaxTokens
	}
	if req.Effort != "" {
		body["reasoning"] = map[string]any{"effort": req.Effort, "summary": "auto"}
	}
	url := o.base + "/responses"
	var r responsesBody
	if req.OnDelta == nil {
		if err := o.http.postJSON(ctx, url, bearer(o.key), body, &r); err != nil {
			return nil, err
		}
		return r.canonical()
	}
	body["stream"] = true
	done := false
	err := o.http.postSSE(ctx, url, bearer(o.key), body, func(_ string, data []byte) error {
		var e struct {
			Type     string          `json:"type"`
			Delta    string          `json:"delta"`
			Response json.RawMessage `json:"response"`
			Message  string          `json:"message"`
		}
		if err := json.Unmarshal(data, &e); err != nil {
			return fmt.Errorf("stream event: %w", err)
		}
		switch e.Type {
		case "response.output_text.delta":
			req.OnDelta(DeltaText, e.Delta)
		case "response.reasoning_summary_text.delta":
			req.OnDelta(DeltaThinking, e.Delta)
		case "response.completed", "response.incomplete", "response.failed":
			done = true
			return json.Unmarshal(e.Response, &r)
		case "error":
			return &APIError{Status: 500, Body: e.Message}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !done {
		return nil, errors.New("stream ended before the response completed")
	}
	return r.canonical()
}

func (r *responsesBody) canonical() (*Response, error) {
	if r.Error != nil && r.Status == "failed" {
		return nil, &APIError{Status: 500, Body: r.Error.Code + ": " + r.Error.Message}
	}
	out := &Response{Usage: Usage{Input: r.Usage.Input - r.Usage.Details.Cached, CacheRead: r.Usage.Details.Cached,
		Output: r.Usage.Output}, StopReason: StopEndTurn}
	for _, item := range r.Output {
		switch str(item["type"]) {
		case "reasoning":
			out.Content = append(out.Content, Block{"type": "openai_reasoning", "item": item})
		case "function_call":
			out.Content = append(out.Content, toolUse(str(item["call_id"]), str(item["name"]), str(item["arguments"])))
			out.StopReason = StopToolUse
		case "message":
			parts, _ := item["content"].([]any)
			for _, p := range parts {
				pb, _ := p.(map[string]any)
				switch str(pb["type"]) {
				case "output_text":
					out.Content = append(out.Content, Block{"type": "text", "text": str(pb["text"])})
				case "refusal":
					out.StopReason = StopRefusal
				}
			}
		}
	}
	if r.Status == "incomplete" {
		out.StopReason = StopMaxTokens
	}
	return out, nil
}

func (o *openAIResponses) input(items []Item) []map[string]any {
	var out []map[string]any
	for _, it := range items {
		if it.Role == "assistant" {
			for _, b := range it.Content {
				switch str(b["type"]) {
				case "openai_reasoning":
					if item, ok := b["item"].(map[string]any); ok {
						out = append(out, item)
					}
				case "text":
					out = append(out, map[string]any{"type": "message", "role": "assistant",
						"content": []map[string]any{{"type": "output_text", "text": str(b["text"])}}})
				case "tool_use":
					args, _ := json.Marshal(b["input"])
					out = append(out, map[string]any{"type": "function_call", "call_id": str(b["id"]),
						"name": str(b["name"]), "arguments": string(args)})
				}
			}
			continue
		}
		var parts []map[string]any
		for _, b := range it.Content {
			switch str(b["type"]) {
			case "tool_result":
				out = append(out, map[string]any{"type": "function_call_output", "call_id": str(b["tool_use_id"]),
					"output": resultText(b["content"])})
			case "text":
				parts = append(parts, map[string]any{"type": "input_text", "text": str(b["text"])})
			case "image":
				img, err := resolveImage(b)
				if err != nil {
					parts = append(parts, map[string]any{"type": "input_text", "text": str(unreadable(err)["text"])})
					continue
				}
				parts = append(parts, map[string]any{"type": "input_image",
					"image_url": "data:" + img.MediaType + ";base64," + img.Data})
			}
		}
		if len(parts) > 0 {
			out = append(out, map[string]any{"role": "user", "content": parts})
		}
	}
	return out
}

func (o *openAIResponses) tools(ts []Tool) []map[string]any {
	out := make([]map[string]any, len(ts))
	for i, t := range ts {
		out[i] = map[string]any{"type": "function", "name": t.Name, "description": t.Description,
			"parameters": t.Schema}
	}
	return out
}
