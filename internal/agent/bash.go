package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

var bashTool = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"command":     map[string]any{"type": "string"},
		"timeout_s":   map[string]any{"type": "integer", "description": "seconds before the command is killed"},
		"description": map[string]any{"type": "string", "description": "a short description of what the command does, in plain words, for the person watching"},
	},
	"required":             []string{"command", "description"},
	"additionalProperties": false,
}

const bashDescription = "Run a bash command (bash -lc) in the working directory. Returns combined stdout+stderr and the " +
	"exit code; the process group is killed after timeout_s seconds (default 120). For a job that should keep " +
	"running, start it detached and log to a file: nohup CMD > LOG 2>&1 &  then read LOG later."

// runBash runs one command. The full output goes to a file; the model gets it truncated in the middle.
func (a *Agent) runBash(ctx context.Context, input map[string]any, k int) string {
	cmd, _ := input["command"].(string)
	timeout := a.Cfg.BashTimeoutS
	if t, ok := input["timeout_s"].(float64); ok {
		timeout = int(t)
	}
	if timeout < 1 || timeout > 86400 {
		return fmt.Sprintf("bash: timeout_s must be between 1 and 86400 seconds, got %d; the command was not run", timeout)
	}
	out := filepath.Join(a.Dir, "log", "outputs", fmt.Sprintf("t%03d_c%d.txt", a.Meta.Turn, k))
	f, err := os.Create(out)
	if err != nil {
		return "bash: " + err.Error()
	}
	c := exec.Command("bash", "-lc", cmd)
	c.Dir = a.Cfg.Workdir
	c.Stdout, c.Stderr = f, f
	c.Env = append(os.Environ(), "LOOM_SESSION="+a.Dir)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // so a timeout or Ctrl-C kills the whole group
	start := time.Now()
	if err := c.Start(); err != nil {
		f.Close()
		return "bash: " + err.Error()
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	killed := ""
	select {
	case err = <-done:
	case <-time.After(time.Duration(timeout) * time.Second):
		syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		err, killed = <-done, "timeout"
	case <-ctx.Done():
		syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		err, killed = <-done, "interrupted"
	}
	f.Close()
	dur := time.Since(start).Seconds()
	rc := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		rc = ee.ExitCode()
	}
	raw, _ := os.ReadFile(out)
	text := truncateMiddle(string(raw), a.Cfg.ToolOutputMaxChars, out)
	a.journal("tool_result", map[string]any{"exit": rc, "killed": killed, "duration_s": dur, "chars": len(raw), "output": out})
	tail := fmt.Sprintf("[exit %d, %.1fs]", rc, dur)
	if killed == "timeout" {
		tail = fmt.Sprintf("[killed after %ds timeout]", timeout)
	} else if killed != "" {
		tail = "[interrupted by the person]"
	}
	if text != "" && text[len(text)-1] != '\n' {
		text += "\n"
	}
	return text + tail
}

func truncateMiddle(s string, limit int, full string) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	half := limit / 2
	return s[:half] + fmt.Sprintf("\n…[%d chars omitted; full output: %s]…\n", len(s)-limit, full) + s[len(s)-half:]
}
