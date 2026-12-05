package trace

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Sj0605-DataSci/loom/internal/agent"
)

func TestRunBecomesOneTrace(t *testing.T) {
	got := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/traces" || r.Header.Get("Authorization") != "Basic x" {
			t.Errorf("path %s auth %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		got <- body
	}))
	defer srv.Close()
	e := &Exporter{Endpoint: srv.URL, Headers: map[string]string{"Authorization": "Basic x"}, Service: "loom",
		Client: srv.Client(), OnError: func(err error) { t.Error(err) }}
	now := time.Now()
	for _, ev := range []agent.Event{
		{Kind: agent.EventRunStart, Fields: map[string]any{"model": "m", "provider": "p"}},
		{Kind: agent.EventModelStart, Turn: 1},
		{Kind: agent.EventModelEnd, Fields: map[string]any{"input": 10, "cache_read": 90, "output": 5}},
		{Kind: agent.EventToolStart, Fields: map[string]any{"name": "bash", "input": map[string]any{"command": "ls"}}},
		{Kind: agent.EventToolEnd, Text: "a.txt"},
		{Kind: agent.EventRunEnd, Fields: map[string]any{"status": agent.StatusDone}},
	} {
		ev.Time = now
		e.Observe(ev)
	}
	body := <-got
	spans := body["resourceSpans"].([]any)[0].(map[string]any)["scopeSpans"].([]any)[0].(map[string]any)["spans"].([]any)
	if len(spans) != 3 {
		t.Fatalf("want model, tool and root spans, got %d", len(spans))
	}
	root := spans[2].(map[string]any)
	for _, s := range spans[:2] {
		if s.(map[string]any)["parentSpanId"] != root["spanId"] || s.(map[string]any)["traceId"] != root["traceId"] {
			t.Fatalf("span not under root: %v", s)
		}
	}
}
