package agent

import (
	"context"
	"fmt"

	"github.com/Sj0605-DataSci/loom/internal/provider"
)

// Call is one tool call as the loop hands it to a tool.
type Call struct {
	Input  map[string]any
	Turn   int
	Index  int    // 1-based position in the turn
	Output string // where the full output may be written
}

// Tool is something the model can call. The loop knows tools only through this, so adding one changes no loop code.
type Tool interface {
	Spec() provider.Tool
	// Run returns what the model reads. A failure is part of that text, never an error: it is the model's to see.
	Run(ctx context.Context, c Call) string
}

// Toolset finds tools by name.
type Toolset map[string]Tool

func NewToolset(tools ...Tool) Toolset {
	ts := Toolset{}
	for _, t := range tools {
		ts[t.Spec().Name] = t
	}
	return ts
}

func (ts Toolset) Specs() []provider.Tool {
	out := make([]provider.Tool, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.Spec())
	}
	return out
}

func (ts Toolset) Run(ctx context.Context, name string, c Call) string {
	if raw, bad := c.Input[provider.InvalidJSONKey]; bad {
		return fmt.Sprintf("%s: arguments are not valid JSON (%.200v); the call was not run", name, raw)
	}
	t, ok := ts[name]
	if !ok {
		return fmt.Sprintf("unknown tool %q", name)
	}
	return t.Run(ctx, c)
}
