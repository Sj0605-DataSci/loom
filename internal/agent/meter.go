package agent

import (
	"fmt"
	"strings"
	"time"
)

// USD per million tokens: input, cache read, cache write, output. From FreeHand's table (read 2026-10). An unknown
// model shows no cost rather than a wrong one; config "pricing" overrides.
type Price struct{ In, Read, Write, Out float64 }

var prices = map[string]Price{
	"claude-fable-5-2":  {8, 0.20, 10, 40},
	"claude-opus-5-5":   {4, 0.20, 5, 20},
	"claude-sonnet-5-5": {2, 0.20, 2.50, 10},
	"claude-haiku-5-5":  {0.10, 0.01, 0.125, 0.50},
	"gpt-6.2-astra":     {8, 0.40, 10, 40},
	"gpt-6-astra":       {10, 1, 12.50, 50},
	"gpt-6.2-sol":       {2, 0.10, 2.50, 10},
	"gpt-6-luna":        {0.10, 0.01, 0.125, 0.50},
	"gemini-4-carbon":   {2, 0.10, 2, 10},
	"deepseek-v4-pro":   {0.66, 0.022, 0.66, 1.98},
}

func priceOf(model string, override *Price) (Price, bool) {
	if override != nil {
		return *override, true
	}
	m := strings.ToLower(model)
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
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

// Meta is the session's meter and counters; saved as meta.json.
type Meta struct {
	ID          string    `json:"id"`
	Cwd         string    `json:"cwd"`
	Model       string    `json:"model"`
	Started     time.Time `json:"started"`
	Turn        int       `json:"turn"`
	Context     int       `json:"context_tokens"`
	Input       int       `json:"input_tokens"`
	Cached      int       `json:"cached_tokens"`
	Output      int       `json:"output_tokens"`
	CostUSD     float64   `json:"cost_usd"`
	CostKnown   bool      `json:"cost_known"`
	ToolCalls   int       `json:"tool_calls"`
	Edits       int       `json:"transcript_edits"`
	Status      string    `json:"status"`
	ElapsedPrev float64   `json:"elapsed_s"` // time spent in earlier runs of this session
	runStart    time.Time
}

func (m *Meta) elapsed() time.Duration {
	return time.Duration(m.ElapsedPrev*float64(time.Second)) + time.Since(m.runStart)
}

func (m *Meta) StatusLine(window int) string {
	w := ""
	if window > 0 {
		w = fmt.Sprintf(" / %s", comma(window))
	}
	cost := ""
	if m.CostKnown {
		cost = fmt.Sprintf(" | $%.2f", m.CostUSD)
	}
	return fmt.Sprintf("[harness] turn %d | context %s%s tokens | total in %s (cached %s) out %s%s | %.1f min elapsed",
		m.Turn, comma(m.Context), w, comma(m.Input+m.Cached), comma(m.Cached), comma(m.Output), cost,
		m.elapsed().Minutes())
}

func comma(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
