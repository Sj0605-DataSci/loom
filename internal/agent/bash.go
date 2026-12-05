//go:build unix

package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/Sj0605-DataSci/loom/internal/provider"
)

// Bash is the one tool: a shell in the working directory.
type Bash struct {
	Workdir        string
	DefaultTimeout time.Duration
	MaxChars       int      // longer output is cut in the middle; the full text stays in the output file
	Env            []string // added to the inherited environment
}

const bashDescription = "Run a bash command (bash -lc) in the working directory. Returns combined stdout+stderr and " +
	"the exit code; the process group is killed after timeout_s seconds (default 120). For a job that should keep " +
	"running, start it detached and log to a file: nohup CMD > LOG 2>&1 &  then read LOG later."

func (b *Bash) Spec() provider.Tool {
	return provider.Tool{Name: "bash", Description: bashDescription, Schema: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command":   map[string]any{"type": "string"},
			"timeout_s": map[string]any{"type": "integer", "description": "seconds before the command is killed"},
			"description": map[string]any{"type": "string",
				"description": "what the command does, in a few plain words, for the person watching"},
		},
		"required":             []string{"command", "description"},
		"additionalProperties": false,
	}}
}

func (b *Bash) Run(ctx context.Context, c Call) string {
	cmd, _ := c.Input["command"].(string)
	timeout := b.DefaultTimeout
	if t, ok := c.Input["timeout_s"].(float64); ok {
		timeout = time.Duration(t) * time.Second
	}
	if timeout < time.Second || timeout > 24*time.Hour {
		return fmt.Sprintf("bash: timeout_s must be between 1 and 86400 seconds, got %v; the command was not run", timeout)
	}
	out, err := os.Create(c.Output)
	if err != nil {
		return "bash: " + err.Error()
	}
	defer out.Close()

	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	p := exec.CommandContext(tctx, "bash", "-lc", cmd)
	p.Dir = b.Workdir
	p.Stdout, p.Stderr = out, out
	p.Env = append(os.Environ(), b.Env...)
	// Its own process group, so a timeout or Ctrl-C kills everything the command started.
	p.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	p.Cancel = func() error { return syscall.Kill(-p.Process.Pid, syscall.SIGKILL) }
	start := time.Now()
	err = p.Run()
	dur := time.Since(start)
	var ended string
	switch {
	case ctx.Err() != nil:
		ended = "[interrupted by the person]"
	case tctx.Err() != nil:
		ended = fmt.Sprintf("[killed after %ds timeout]", int(timeout.Seconds()))
	default:
		ended = fmt.Sprintf("[exit %d, %.1fs]", exitCode(err), dur.Seconds())
	}
	raw, _ := os.ReadFile(c.Output)
	text := truncateMiddle(string(raw), b.MaxChars, c.Output)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + ended
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		return -1
	}
	return 0
}

func truncateMiddle(s string, limit int, full string) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	half := limit / 2
	return s[:half] + fmt.Sprintf("\n…[%d chars omitted; full output: %s]…\n", len(s)-limit, full) + s[len(s)-half:]
}
