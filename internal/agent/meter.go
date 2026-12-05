package agent

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Sj0605-DataSci/loom/internal/provider"
)

// Price is USD per million tokens.
type Price struct {
	In    float64 `json:"input"`
	Read  float64 `json:"cache_read"`
	Write float64 `json:"cache_write"`
	Out   float64 `json:"output"`
}

// Built-in list prices (Anthropic 2026-11, OpenAI 2026-10). An unknown model shows no cost rather than a wrong one;
// local models cost nothing per token; config "pricing" overrides.
var prices = map[string]Price{
	"claude-fable-5-2":  {8, 0.20, 10, 40},
	"claude-opus-5-5":   {4, 0.20, 5, 20},
	"claude-opus-5":     {5, 0.50, 6.25, 25},
	"claude-sonnet-5-5": {2, 0.10, 2.50, 10},
	"claude-haiku-5-5":  {0.10, 0.01, 0.125, 0.50},
	"gpt-6.2-astra":     {8, 0.40, 10, 40},
	"gpt-6-astra":       {10, 1, 12.50, 50},
	"gpt-6.2-sol":       {2, 0.10, 2.50, 10},
	"gpt-6-luna":        {0.10, 0.01, 0.125, 0.50},
}

var free = map[string]bool{"ollama": true, "vllm": true, "llamacpp": true}

func priceOf(cfg Config) (Price, bool) {
	if cfg.Pricing != nil {
		return *cfg.Pricing, true
	}
	if free[cfg.Provider] {
		return Price{}, true
	}
	m := strings.ToLower(cfg.Model)
	if p, ok := prices[m]; ok {
		return p, true
	}
	for k, p := range prices { // gateway prefixes: gw-claude-opus-5-5
		if strings.HasSuffix(m, "-"+k) {
			return p, true
		}
	}
	return Price{}, false
}

// Meter counts what a session has used. It is part of meta.json.
type Meter struct {
	Turn      int     `json:"turn"`
	Context   int     `json:"context_tokens"`
	Input     int     `json:"input_tokens"`
	Cached    int     `json:"cached_tokens"`
	Output    int     `json:"output_tokens"`
	CostUSD   float64 `json:"cost_usd"`
	CostKnown bool    `json:"cost_known"`
	ToolCalls int     `json:"tool_calls"`
	Edits     int     `json:"transcript_edits"`
	ElapsedS  float64 `json:"elapsed_s"` // time spent in earlier runs of this session

	runStart time.Time
}

// Add records one model call.
func (m *Meter) Add(u provider.Usage, p Price, known bool) {
	m.Context = u.Context()
	m.Input += u.Input + u.CacheWrite
	m.Cached += u.CacheRead
	m.Output += u.Output
	m.CostKnown = known
	if known {
		m.CostUSD += (float64(u.Input)*p.In + float64(u.CacheRead)*p.Read + float64(u.CacheWrite)*p.Write +
			float64(u.Output)*p.Out) / 1e6
	}
}

// Start begins timing a run; Stop folds it into ElapsedS.
func (m *Meter) Start() { m.runStart = time.Now() }

func (m *Meter) Stop() {
	m.ElapsedS = m.Elapsed().Seconds()
	m.runStart = time.Time{}
}

func (m *Meter) Elapsed() time.Duration {
	d := time.Duration(m.ElapsedS * float64(time.Second))
	if !m.runStart.IsZero() {
		d += time.Since(m.runStart)
	}
	return d
}

// StatusLine is the line the model reads after every turn.
func (m *Meter) StatusLine(window int) string {
	w := ""
	if window > 0 {
		w = " / " + comma(window)
	}
	cost := ""
	if m.CostKnown {
		cost = fmt.Sprintf(" | $%.2f", m.CostUSD)
	}
	return fmt.Sprintf("[harness] turn %d | context %s%s tokens | total in %s (cached %s) out %s%s | %.1f min elapsed",
		m.Turn, comma(m.Context), w, comma(m.Input+m.Cached), comma(m.Cached), comma(m.Output), cost,
		m.Elapsed().Minutes())
}

func comma(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
