package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// serve answers every request with body (an SSE stream when it starts with "event:" or "data:") and keeps the
// decoded request.
func serve(t *testing.T, body string) (*httptest.Server, *map[string]any) {
	t.Helper()
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		if strings.HasPrefix(body, "event:") || strings.HasPrefix(body, "data:") {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func sse(events ...string) string { return strings.Join(events, "\n\n") + "\n\n" }

var transcript = []Item{
	{Role: "user", Content: []Block{{"type": "text", "text": "hi"}}},
	{Role: "assistant", Content: []Block{
		{"type": "thinking", "thinking": "", "signature": "sig"},
		{"type": "tool_use", "id": "c1", "name": "bash", "input": map[string]any{"command": "ls"}}}},
	{Role: "user", Content: []Block{{"type": "tool_result", "tool_use_id": "c1", "content": "a.txt"}}},
}

func TestAnthropicStreamAssemblesBlocks(t *testing.T) {
	srv, got := serve(t, sse(
		`event: message_start`+"\n"+`data: {"type":"message_start","message":{"usage":{"input_tokens":10,"cache_read_input_tokens":90}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"s1"}}`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"c2","name":"bash","input":{}}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"command\":"}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"pwd\"}"}}`,
		`data: {"type":"content_block_stop","index":1}`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":7}}`,
		`data: {"type":"message_stop"}`))
	p, _ := New("anthropic", Options{Base: srv.URL, Fallbacks: true})
	var thinking string
	resp, err := p.Call(context.Background(), Request{Model: "claude-opus-5-5", Items: transcript, Effort: "high",
		OnDelta: func(k DeltaKind, s string) {
			if k == DeltaThinking {
				thinking += s
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	if thinking != "hmm" || resp.Content[0]["signature"] != "s1" {
		t.Fatalf("thinking %q / %v", thinking, resp.Content[0])
	}
	if cmd := resp.Content[1]["input"].(map[string]any)["command"]; cmd != "pwd" || resp.StopReason != StopToolUse {
		t.Fatalf("tool use: %v %s", resp.Content[1], resp.StopReason)
	}
	if u := resp.Usage; u.Context() != 100 || u.Output != 7 {
		t.Fatalf("usage %+v", u)
	}
	req := *got
	if req["fallbacks"] != "default" || req["output_config"].(map[string]any)["effort"] != "high" ||
		req["thinking"].(map[string]any)["type"] != "adaptive" {
		t.Fatalf("request: %v", req)
	}
	// thinking blocks go back unchanged on the same API
	if b := req["messages"].([]any)[1].(map[string]any)["content"].([]any)[0].(map[string]any); b["signature"] != "sig" {
		t.Fatalf("thinking not sent back: %v", b)
	}
}

func TestChatStreamAndForeignBlocks(t *testing.T) {
	srv, got := serve(t, sse(
		`data: {"choices":[{"delta":{"content":"Run"}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"x","function":{"name":"bash","arguments":"{\"comm"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"and\":\"ls\"}"}}]},"finish_reason":"tool_calls"}]}`,
		`data: {"choices":[],"usage":{"prompt_tokens":50,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":20}}}`,
		`data: [DONE]`))
	p, _ := New("ollama", Options{Base: srv.URL})
	var text string
	resp, err := p.Call(context.Background(), Request{Model: "qwen3:32b", Items: transcript,
		OnDelta: func(_ DeltaKind, s string) { text += s }})
	if err != nil {
		t.Fatal(err)
	}
	if text != "Run" || resp.StopReason != StopToolUse || resp.Usage.CacheRead != 20 || resp.Usage.Input != 30 {
		t.Fatalf("%q %s %+v", text, resp.StopReason, resp.Usage)
	}
	if resp.Content[1]["input"].(map[string]any)["command"] != "ls" {
		t.Fatalf("tool call: %v", resp.Content[1])
	}
	msgs := (*got)["messages"].([]any)
	if a := msgs[2].(map[string]any); a["content"] != "" || len(a["tool_calls"].([]any)) != 1 {
		t.Fatalf("thinking leaked into chat or call lost: %v", a)
	}
	if tool := msgs[3].(map[string]any); tool["role"] != "tool" || tool["content"] != "a.txt" {
		t.Fatalf("tool result: %v", tool)
	}
}

func TestResponsesKeepsReasoningItems(t *testing.T) {
	srv, got := serve(t, `{"status":"completed","output":[
		{"type":"reasoning","id":"r1","encrypted_content":"enc"},
		{"type":"function_call","call_id":"f1","name":"bash","arguments":"{\"command\":\"ls\"}"}],
		"usage":{"input_tokens":40,"output_tokens":4,"input_tokens_details":{"cached_tokens":30}}}`)
	p, _ := New("openai", Options{Base: srv.URL})
	resp, err := p.Call(context.Background(), Request{Model: "gpt-6.2-astra", Items: transcript})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content[0]["type"] != "openai_reasoning" || resp.StopReason != StopToolUse || resp.Usage.Input != 10 {
		t.Fatalf("%v %s %+v", resp.Content, resp.StopReason, resp.Usage)
	}
	input := (*got)["input"].([]any)
	if fc := input[1].(map[string]any); fc["type"] != "function_call" || fc["call_id"] != "c1" {
		t.Fatalf("history: %v", input)
	}
	if out := input[2].(map[string]any); out["type"] != "function_call_output" || out["output"] != "a.txt" {
		t.Fatalf("history: %v", input)
	}
}

func TestResolve(t *testing.T) {
	for spec, want := range map[string][2]string{
		"claude-opus-5-5":         {"anthropic", "claude-opus-5-5"},
		"gpt-6.2-astra":           {"openai", "gpt-6.2-astra"},
		"o4-mini":                 {"openai", "o4-mini"},
		"ollama/qwen3:32b":        {"ollama", "qwen3:32b"},
		"hf/Qwen/Qwen3-Coder-30B": {"hf", "Qwen/Qwen3-Coder-30B"},
		"olmo-3":                  {"ollama", "olmo-3"},
	} {
		if p, m := Resolve(spec); p != want[0] || m != want[1] {
			t.Errorf("Resolve(%q) = %s, %s", spec, p, m)
		}
	}
}

func TestRetriesOverloadNotBadRequest(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(529)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	h := &httpClient{client: srv.Client(), maxAttempts: 4, backoff: func(int) time.Duration { return 0 }}
	err := h.postJSON(context.Background(), srv.URL, nil, map[string]any{}, &struct{}{})
	if calls != 2 || err == nil || !strings.Contains(err.Error(), "HTTP 400") {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
