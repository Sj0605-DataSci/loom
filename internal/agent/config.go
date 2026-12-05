package agent

import (
	"errors"
	"fmt"
)

// Config is a session's settings, saved as config.json in the session directory.
type Config struct {
	Model              string  `json:"model"`    // the name the API is asked for
	Provider           string  `json:"provider"` // a provider.Presets name
	APIBase            string  `json:"api_base,omitempty"`
	APIKeyEnv          string  `json:"api_key_env,omitempty"`
	Effort             string  `json:"effort,omitempty"`
	Stream             bool    `json:"stream"`
	Fallbacks          bool    `json:"fallbacks"` // Anthropic server-side refusal fallback
	MaxOutputTokens    int     `json:"max_output_tokens,omitempty"`
	Workdir            string  `json:"workdir"`
	BashTimeoutS       int     `json:"bash_timeout_s"`
	ToolOutputMaxChars int     `json:"tool_output_max_chars"`
	StatusLine         bool    `json:"status_line"`
	MaxTurns           int     `json:"max_turns,omitempty"`
	MaxCostUSD         float64 `json:"max_cost_usd,omitempty"`
	ContextWindow      int     `json:"context_window,omitempty"`
	Pricing            *Price  `json:"pricing,omitempty"` // USD per million tokens; nil = the built-in table
}

// DefaultConfig is Claude Opus 5.5 at high effort: its API default is medium, below what long agentic work wants.
func DefaultConfig() Config {
	return Config{
		Model: "claude-opus-5-5", Provider: "anthropic", Effort: "high", Stream: true, Fallbacks: true,
		BashTimeoutS: 120, ToolOutputMaxChars: 40000, StatusLine: true, MaxTurns: 1000, ContextWindow: 1_000_000,
	}
}

func (c Config) Validate() error {
	var errs []error
	if c.Model == "" {
		errs = append(errs, errors.New("model is empty"))
	}
	if c.Workdir == "" {
		errs = append(errs, errors.New("workdir is empty"))
	}
	if c.BashTimeoutS < 1 {
		errs = append(errs, fmt.Errorf("bash_timeout_s must be at least 1, got %d", c.BashTimeoutS))
	}
	return errors.Join(errs...)
}
