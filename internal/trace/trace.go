// Package trace exports a session's events as OpenTelemetry spans over OTLP/HTTP (JSON encoding), so any OTel
// backend can show them: Langfuse, Logfire, Jaeger, Honeycomb, Grafana Tempo, or a collector.
//
// One trace per run: a root "agent.run" span, a "chat <model>" span per model call (GenAI semantic conventions),
// and an "execute_tool <name>" span per tool call.
package trace

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Sj0605-DataSci/loom/internal/agent"
)

// Exporter is an agent.Observer that buffers a run's spans and sends them when the run ends.
type Exporter struct {
	Endpoint string            // base URL; spans go to Endpoint + "/v1/traces"
	Headers  map[string]string // e.g. Authorization
	Service  string
	Session  string
	Client   *http.Client
	OnError  func(error)

	mu      sync.Mutex
	traceID string
	root    *span
	model   *span
	tool    *span
	done    []*span
}

// FromEnv builds an exporter from the standard OTel variables, or returns nil when OTEL_EXPORTER_OTLP_ENDPOINT is
// unset. OTEL_EXPORTER_OTLP_HEADERS is "k1=v1,k2=v2".
func FromEnv(session string) *Exporter {
	ep := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	if ep == "" {
		return nil
	}
	headers := map[string]string{}
	for _, kv := range strings.Split(os.Getenv("OTEL_EXPORTER_OTLP_HEADERS"), ",") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			headers[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	service := os.Getenv("OTEL_SERVICE_NAME")
	if service == "" {
		service = "loom"
	}
	return &Exporter{Endpoint: strings.TrimRight(ep, "/"), Headers: headers, Service: service, Session: session,
		Client:  &http.Client{Timeout: 10 * time.Second},
		OnError: func(err error) { fmt.Fprintln(os.Stderr, "loom: trace export:", err) }}
}

type span struct {
	id, parent, name string
	start, end       time.Time
	attrs            map[string]any
	err              string
}

func (e *Exporter) Observe(ev agent.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch ev.Kind {
	case agent.EventRunStart:
		e.traceID, e.done = randomHex(16), nil
		e.root = e.open("agent.run", "", ev.Time, map[string]any{"session.id": e.Session,
			"gen_ai.request.model": ev.Fields["model"], "gen_ai.system": ev.Fields["provider"]})
	case agent.EventModelStart:
		e.model = e.open("chat", e.rootID(), ev.Time, map[string]any{"gen_ai.operation.name": "chat",
			"loom.turn": ev.Turn})
	case agent.EventModelEnd:
		if e.model != nil {
			a := e.model.attrs
			a["gen_ai.usage.input_tokens"] = num(ev.Fields["input"]) + num(ev.Fields["cache_read"]) +
				num(ev.Fields["cache_write"])
			a["gen_ai.usage.cache_read_input_tokens"] = ev.Fields["cache_read"]
			a["gen_ai.usage.output_tokens"] = ev.Fields["output"]
			a["gen_ai.response.finish_reasons"] = fmt.Sprint(ev.Fields["stop_reason"])
			a["loom.cost_usd"] = ev.Fields["cost_usd"]
			e.close(&e.model, ev.Time, "")
		}
	case agent.EventToolStart:
		name := fmt.Sprint(ev.Fields["name"])
		attrs := map[string]any{"gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": name, "loom.turn": ev.Turn}
		if in, ok := ev.Fields["input"].(map[string]any); ok {
			attrs["loom.command"] = clip(fmt.Sprint(in["command"]), 2000)
			attrs["loom.description"] = in["description"]
		}
		e.tool = e.open("execute_tool "+name, e.rootID(), ev.Time, attrs)
	case agent.EventToolEnd:
		if e.tool != nil {
			e.tool.attrs["loom.result"] = clip(ev.Text, 4000)
			e.close(&e.tool, ev.Time, "")
		}
	case agent.EventError:
		if e.model != nil {
			e.close(&e.model, ev.Time, ev.Text)
		}
	case agent.EventRunEnd:
		if e.root == nil {
			return
		}
		e.root.attrs["loom.status"] = fmt.Sprint(ev.Fields["status"])
		e.root.attrs["loom.cost_usd"] = ev.Fields["cost_usd"]
		e.close(&e.root, ev.Time, "")
		spans := e.done
		e.done = nil
		go e.send(spans) // the loop does not wait on the network
	}
}

func (e *Exporter) rootID() string {
	if e.root == nil {
		return ""
	}
	return e.root.id
}

func (e *Exporter) open(name, parent string, t time.Time, attrs map[string]any) *span {
	if e.traceID == "" {
		e.traceID = randomHex(16)
	}
	return &span{id: randomHex(8), parent: parent, name: name, start: t, attrs: attrs}
}

func (e *Exporter) close(s **span, t time.Time, errText string) {
	(*s).end, (*s).err = t, errText
	e.done = append(e.done, *s)
	*s = nil
}

// send posts one run's spans; failures are reported, never fatal to the run.
func (e *Exporter) send(spans []*span) {
	body := e.payload(spans)
	raw, err := json.Marshal(body)
	if err != nil {
		e.OnError(err)
		return
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, e.Endpoint+"/v1/traces",
		bytes.NewReader(raw))
	if err != nil {
		e.OnError(err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range e.Headers {
		req.Header.Set(k, v)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		e.OnError(err)
		return
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		e.OnError(fmt.Errorf("OTLP endpoint answered HTTP %d", resp.StatusCode))
	}
}

// payload is the OTLP/JSON ExportTraceServiceRequest.
func (e *Exporter) payload(spans []*span) map[string]any {
	out := make([]map[string]any, len(spans))
	for i, s := range spans {
		o := map[string]any{
			"traceId": e.traceID, "spanId": s.id, "name": s.name, "kind": 1,
			"startTimeUnixNano": strconv.FormatInt(s.start.UnixNano(), 10), "endTimeUnixNano": strconv.FormatInt(s.end.UnixNano(), 10),
			"attributes": attributes(s.attrs),
		}
		if s.parent != "" {
			o["parentSpanId"] = s.parent
		}
		if s.err != "" {
			o["status"] = map[string]any{"code": 2, "message": clip(s.err, 1000)}
		}
		out[i] = o
	}
	return map[string]any{"resourceSpans": []any{map[string]any{
		"resource":   map[string]any{"attributes": attributes(map[string]any{"service.name": e.Service})},
		"scopeSpans": []any{map[string]any{"scope": map[string]any{"name": "loom"}, "spans": out}},
	}}}
}

func attributes(m map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(m))
	for k, v := range m {
		var val map[string]any
		switch x := v.(type) {
		case nil:
			continue
		case int:
			val = map[string]any{"intValue": strconv.Itoa(x)}
		case float64:
			val = map[string]any{"doubleValue": x}
		case bool:
			val = map[string]any{"boolValue": x}
		default:
			val = map[string]any{"stringValue": fmt.Sprint(x)}
		}
		out = append(out, map[string]any{"key": k, "value": val})
	}
	return out
}

func num(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case float64:
		return int(x)
	}
	return 0
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
