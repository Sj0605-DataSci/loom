package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// openAIChat speaks Chat Completions: OpenAI, Ollama, vLLM, llama.cpp, Hugging Face, OpenRouter, LiteLLM.
type openAIChat struct {
	http      *httpClient
	base, key string
}

type chatToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatMessage struct {
	Content   string         `json:"content"`
	Reasoning string         `json:"reasoning_content"` // vLLM, DeepSeek, llama.cpp: thinking text, not sent back
	Refusal   string         `json:"refusal"`
	ToolCalls []chatToolCall `json:"tool_calls"`
}

type chatUsage struct {
	Prompt     int `json:"prompt_tokens"`
	Completion int `json:"completion_tokens"`
	Details    struct {
		Cached int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

type chatResponse struct {
	Choices []struct {
		Message      chatMessage `json:"message"`
		Delta        chatMessage `json:"delta"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Usage *chatUsage `json:"usage"`
}

func (o *openAIChat) Call(ctx context.Context, req Request) (*Response, error) {
	body := map[string]any{"model": req.Model, "messages": ChatMessages(req.System, req.Items),
		"tools": ChatTools(req.Tools)}
	if req.MaxTokens > 0 {
		body["max_completion_tokens"] = req.MaxTokens
	}
	if req.Effort != "" {
		body["reasoning_effort"] = req.Effort
	}
	url := o.base + "/chat/completions"
	if req.OnDelta == nil {
		var r chatResponse
		if err := o.http.postJSON(ctx, url, bearer(o.key), body, &r); err != nil {
			return nil, err
		}
		if len(r.Choices) == 0 {
			return nil, errors.New("response has no choices")
		}
		return canonicalChat(r.Choices[0].Message, r.Choices[0].FinishReason, r.Usage)
	}
	body["stream"] = true
	body["stream_options"] = map[string]any{"include_usage": true}
	acc := &chatStream{onDelta: req.OnDelta}
	if err := o.http.postSSE(ctx, url, bearer(o.key), body, acc.event); err != nil {
		return nil, err
	}
	return canonicalChat(acc.msg, acc.finish, acc.usage)
}

// chatStream assembles streamed chunks into one message: text appends, tool calls are keyed by index.
type chatStream struct {
	onDelta func(DeltaKind, string)
	msg     chatMessage
	finish  string
	usage   *chatUsage
}

func (s *chatStream) event(_ string, data []byte) error {
	var r chatResponse
	if err := json.Unmarshal(data, &r); err != nil {
		return fmt.Errorf("stream chunk: %w", err)
	}
	if r.Usage != nil {
		s.usage = r.Usage
	}
	for _, c := range r.Choices {
		d := c.Delta
		if d.Content != "" {
			s.msg.Content += d.Content
			s.onDelta(DeltaText, d.Content)
		}
		if d.Reasoning != "" {
			s.onDelta(DeltaThinking, d.Reasoning)
		}
		s.msg.Refusal += d.Refusal
		for _, tc := range d.ToolCalls {
			for len(s.msg.ToolCalls) <= tc.Index {
				s.msg.ToolCalls = append(s.msg.ToolCalls, chatToolCall{Index: len(s.msg.ToolCalls)})
			}
			t := &s.msg.ToolCalls[tc.Index]
			if tc.ID != "" {
				t.ID = tc.ID
			}
			t.Function.Name += tc.Function.Name
			t.Function.Arguments += tc.Function.Arguments
		}
		if c.FinishReason != "" {
			s.finish = c.FinishReason
		}
	}
	return nil
}

func canonicalChat(m chatMessage, finish string, u *chatUsage) (*Response, error) {
	out := &Response{}
	if u != nil {
		out.Usage = Usage{Input: u.Prompt - u.Details.Cached, CacheRead: u.Details.Cached, Output: u.Completion}
	}
	if m.Content != "" {
		out.Content = append(out.Content, Block{"type": "text", "text": m.Content})
	}
	for i, tc := range m.ToolCalls {
		if tc.ID == "" { // some local servers omit ids; results are matched by id, so make one
			tc.ID = fmt.Sprintf("call_%d", i)
		}
		out.Content = append(out.Content, toolUse(tc.ID, tc.Function.Name, tc.Function.Arguments))
	}
	switch {
	case m.Refusal != "":
		out.StopReason = StopRefusal
	case finish == "length":
		out.StopReason = StopMaxTokens
	case len(m.ToolCalls) > 0:
		out.StopReason = StopToolUse
	default:
		out.StopReason = StopEndTurn
	}
	return out, nil
}

// toolUse is the canonical block for a call whose arguments arrived as JSON text.
func toolUse(id, name, args string) Block {
	var input any = map[string]any{}
	if strings.TrimSpace(args) != "" {
		if err := json.Unmarshal([]byte(args), &input); err != nil {
			input = map[string]any{InvalidJSONKey: args}
		}
	}
	return Block{"type": "tool_use", "id": id, "name": name, "input": input}
}

// ChatMessages renders a transcript in Chat Completions form: the format of every OpenAI-compatible server, and of
// the chat datasets fine-tuning libraries (Unsloth, TRL) train on.
func ChatMessages(system string, items []Item) []map[string]any {
	msgs := make([]map[string]any, 1, len(items)+1)
	msgs[0] = map[string]any{"role": "system", "content": system}
	for _, it := range items {
		msgs = append(msgs, chatMessages(it)...)
	}
	return msgs
}

// chatMessages turns one canonical item into Chat Completions messages: tool results become role "tool" messages.
func chatMessages(it Item) []map[string]any {
	if it.Role == "assistant" {
		text, calls := splitAssistant(it, APIOpenAIChat)
		m := map[string]any{"role": "assistant", "content": strings.Join(text, "\n")}
		if len(calls) > 0 {
			cs := make([]map[string]any, len(calls))
			for i, c := range calls {
				cs[i] = map[string]any{"id": c.ID, "type": "function",
					"function": map[string]any{"name": c.Name, "arguments": c.Arguments}}
			}
			m["tool_calls"] = cs
		}
		return []map[string]any{m}
	}
	var out []map[string]any
	var parts []map[string]any
	for _, b := range it.Content {
		switch str(b["type"]) {
		case "tool_result":
			out = append(out, map[string]any{"role": "tool", "tool_call_id": str(b["tool_use_id"]),
				"content": resultText(b["content"])})
		case "text":
			parts = append(parts, map[string]any{"type": "text", "text": str(b["text"])})
		case "image":
			img, err := resolveImage(b)
			if err != nil {
				parts = append(parts, unreadable(err))
				continue
			}
			parts = append(parts, map[string]any{"type": "image_url",
				"image_url": map[string]any{"url": "data:" + img.MediaType + ";base64," + img.Data}})
		}
	}
	if len(parts) > 0 {
		out = append(out, map[string]any{"role": "user", "content": parts})
	}
	return out
}

// ChatTools renders tool declarations in Chat Completions form.
func ChatTools(ts []Tool) []map[string]any {
	out := make([]map[string]any, len(ts))
	for i, t := range ts {
		out[i] = map[string]any{"type": "function", "function": map[string]any{
			"name": t.Name, "description": t.Description, "parameters": t.Schema}}
	}
	return out
}

type call struct{ ID, Name, Arguments string }

// splitAssistant takes the text and tool calls out of an assistant item, leaving what api cannot read.
func splitAssistant(it Item, api API) (text []string, calls []call) {
	for _, b := range it.Content {
		if foreign(b, api) {
			continue
		}
		switch str(b["type"]) {
		case "text":
			text = append(text, str(b["text"]))
		case "tool_use":
			args, _ := json.Marshal(b["input"]) // input came from JSON, so it re-encodes
			calls = append(calls, call{ID: str(b["id"]), Name: str(b["name"]), Arguments: string(args)})
		}
	}
	return text, calls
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
