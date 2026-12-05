package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Context is what the first message of a session tells the model about where it is.
type Context struct {
	Cwd         string
	Platform    string   // one line: OS, FUSE, mount tools
	Commands    string   // one line: the research commands and how to list them
	Instruction []string // instruction files, read if they exist
	Skills      []Skill
	MaxChars    int // per instruction file; 0 = 40000
}

// Block renders the context. Nothing is added for what is not there.
func (c Context) Block() string {
	var b strings.Builder
	b.WriteString("<context>\n<environment>\n")
	fmt.Fprintf(&b, "working directory: %s\ndate: %s\nplatform: %s\n", c.Cwd, time.Now().Format("2006-01-02"),
		c.Platform)
	if c.Commands != "" {
		fmt.Fprintf(&b, "research commands: %s\n", c.Commands)
	}
	b.WriteString("</environment>\n")
	limit := c.MaxChars
	if limit == 0 {
		limit = 40000
	}
	for _, f := range c.Instruction {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		t := strings.TrimSpace(string(raw))
		if len(t) > limit {
			t = t[:limit] + "\n…[truncated; full file: " + f + "]"
		}
		fmt.Fprintf(&b, "<instructions path=%q>\n%s\n</instructions>\n", f, t)
	}
	if len(c.Skills) > 0 {
		b.WriteString("<skills>\nInstructions and reference prompts for particular kinds of task, one folder each. " +
			"Read a file when your task matches its description.\n")
		for _, s := range c.Skills {
			fmt.Fprintf(&b, "- %s: %s (%s)\n", s.Name, s.Description, s.Path)
		}
		b.WriteString("</skills>\n")
	}
	b.WriteString("</context>\n\n")
	return b.String()
}

// InstructionFiles are the files a session reads instructions from: the person's, then the project's.
func InstructionFiles(cwd string) []string {
	return []string{filepath.Join(Home(), "AGENTS.md"), filepath.Join(cwd, "AGENTS.md"), filepath.Join(cwd, "CLAUDE.md")}
}
