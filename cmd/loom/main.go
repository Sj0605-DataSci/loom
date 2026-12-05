// loom: a research harness. FreeHand's design (one bash tool, a context the model edits, a meter) with NoteWeave's
// research prompts as skills and its tools as commands.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Sj0605-DataSci/loom/assets"
	"github.com/Sj0605-DataSci/loom/internal/agent"
	"github.com/Sj0605-DataSci/loom/internal/tools"
)

const version = "0.1.0"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "tool":
			os.Exit(tools.Main(os.Args[2:]))
		case "sessions":
			listSessions()
			return
		case "version":
			fmt.Println("loom", version)
			return
		}
	}
	task := flag.String("p", "", "run this task headless: activity on stderr, the final reply on stdout")
	cont := flag.Bool("c", false, "continue the last session in this directory")
	model := flag.String("model", "", "model, e.g. claude-opus-5-5, gpt-6.2-astra, qwen3:32b")
	prov := flag.String("provider", "", "anthropic | openai-chat (default: from the model name)")
	base := flag.String("api-base", "", "API base URL, e.g. http://localhost:11434/v1 for Ollama")
	keyEnv := flag.String("api-key-env", "", "environment variable holding the API key")
	maxCost := flag.Float64("max-cost", 0, "stop when the session's cost passes this many USD")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: loom [flags]           interactive session in this directory\n"+
			"       loom -p TASK [flags]   headless\n       loom tool ...          research commands\n"+
			"       loom sessions          list sessions\n\nflags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	cwd, _ := os.Getwd()
	cfg := agent.DefaultConfig()
	cfg.Workdir = cwd
	if *model != "" {
		cfg.Model = *model
		if !strings.HasPrefix(*model, "claude") && *prov == "" {
			cfg.Provider, cfg.APIKeyEnv = "openai-chat", "OPENAI_API_KEY"
		}
	}
	if *prov != "" {
		cfg.Provider = *prov
		if *prov == "openai-chat" && *keyEnv == "" {
			cfg.APIKeyEnv = "OPENAI_API_KEY"
		}
	}
	if *base != "" {
		cfg.APIBase = *base
	}
	if *keyEnv != "" {
		cfg.APIKeyEnv = *keyEnv
	}
	cfg.MaxCostUSD = *maxCost

	skillsDir, err := installSkills()
	if err != nil {
		fail(err)
	}
	dir := ""
	if *cont {
		dir = lastSession(cwd)
		if dir == "" {
			fail(fmt.Errorf("no earlier session in %s", cwd))
		}
	} else {
		dir = filepath.Join(home(), "sessions", time.Now().Format("20060102-150405")+"-"+short(cwd))
	}
	a, err := agent.Open(dir, cfg, assets.Prompt)
	if err != nil {
		fail(err)
	}
	first := len(a.Items) == 0
	ctxBlock := func() string {
		if !first {
			return ""
		}
		first = false
		return contextBlock(cwd, skillsDir)
	}

	if *task != "" {
		a.OnEvent = display(os.Stderr)
		a.Submit(ctxBlock() + *task)
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		status, reply := a.Run(ctx)
		stop()
		fmt.Fprintf(os.Stderr, "\n[%s] session: %s\n", status, dir)
		fmt.Println(reply)
		if status != "done" {
			os.Exit(1)
		}
		return
	}
	repl(a, dir, ctxBlock)
}

func repl(a *agent.Agent, dir string, ctxBlock func() string) {
	a.OnEvent = display(os.Stdout)
	fmt.Printf("loom %s · %s via %s · session %s\n", version, a.Cfg.Model, a.Cfg.Provider, filepath.Base(dir))
	fmt.Println("Enter a message; end a line with \\ to continue it. Ctrl-C interrupts a turn, Ctrl-D exits.")
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<24)
	for {
		fmt.Print("\n› ")
		var lines []string
		for in.Scan() {
			l := in.Text()
			if strings.HasSuffix(l, "\\") {
				lines = append(lines, strings.TrimSuffix(l, "\\"))
				fmt.Print("  ")
				continue
			}
			lines = append(lines, l)
			break
		}
		if len(lines) == 0 {
			fmt.Println()
			return
		}
		text := strings.TrimSpace(strings.Join(lines, "\n"))
		switch text {
		case "":
			continue
		case "/exit", "/quit":
			return
		case "/status":
			fmt.Println(a.Meta.StatusLine(a.Cfg.ContextWindow))
			continue
		}
		a.Submit(ctxBlock() + text)
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		status, _ := a.Run(ctx)
		stop()
		if status != "done" {
			fmt.Printf("[%s]\n", status)
		}
	}
}

// display prints what the person needs to follow a turn: replies, the description of each command, failures.
func display(w *os.File) func(agent.Event) {
	return func(e agent.Event) {
		switch e.Kind {
		case "assistant":
			fmt.Fprintf(w, "\n%s\n", e.Text)
		case "tool_start":
			d, _ := e.Data["description"].(string)
			c, _ := e.Data["command"].(string)
			if d == "" {
				d = firstLine(c)
			}
			fmt.Fprintf(w, "\x1b[2m• %s\x1b[0m\n", d)
		case "tool_end":
			if i := strings.LastIndex(e.Text, "\n["); i >= 0 || strings.HasPrefix(e.Text, "[") {
				tail := e.Text[i+1:]
				if !strings.HasPrefix(tail, "[exit 0,") {
					fmt.Fprintf(w, "\x1b[2m  %s\x1b[0m\n", tail)
				}
			}
		case "usage":
			fmt.Fprintf(w, "\x1b[2m  %s\x1b[0m\n", strings.TrimPrefix(e.Text, "[harness] "))
		}
	}
}

// contextBlock goes once at the start of a session: environment, the person's and the project's instructions, the
// skills, and the research commands. Nothing is added for what is not there.
func contextBlock(cwd, skillsDir string) string {
	self, _ := os.Executable()
	var b strings.Builder
	b.WriteString("<context>\n<environment>\n")
	fmt.Fprintf(&b, "working directory: %s\ndate: %s\nplatform: %s\n", cwd, time.Now().Format("2006-01-02"),
		tools.ProbeFS().Line())
	fmt.Fprintf(&b, "research commands: %s tool --help (paper search, BibTeX, PDF text, datasets, filesystems)\n", self)
	b.WriteString("</environment>\n")
	for _, f := range []string{filepath.Join(home(), "AGENTS.md"), filepath.Join(cwd, "AGENTS.md"),
		filepath.Join(cwd, "CLAUDE.md")} {
		if raw, err := os.ReadFile(f); err == nil {
			t := string(raw)
			if len(t) > 40000 {
				t = t[:40000] + "\n…[truncated; full file: " + f + "]"
			}
			fmt.Fprintf(&b, "<instructions path=%q>\n%s\n</instructions>\n", f, strings.TrimSpace(t))
		}
	}
	var rows []string
	for _, d := range []string{skillsDir, filepath.Join(cwd, ".loom", "skills")} {
		matches, _ := filepath.Glob(filepath.Join(d, "*", "SKILL.md"))
		for _, m := range matches {
			if desc := skillDescription(m); desc != "" {
				rows = append(rows, fmt.Sprintf("- %s: %s (%s)", filepath.Base(filepath.Dir(m)), desc, m))
			}
		}
	}
	if len(rows) > 0 {
		b.WriteString("<skills>\nInstructions and reference prompts for particular kinds of task, one folder each. " +
			"Read a file when your task matches its description.\n" + strings.Join(rows, "\n") + "\n</skills>\n")
	}
	b.WriteString("</context>\n\n")
	return b.String()
}

func skillDescription(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(l, "description:") {
			return strings.TrimSpace(strings.TrimPrefix(l, "description:"))
		}
	}
	return ""
}

// installSkills writes the embedded skills to ~/.loom/skills, replacing them when the binary's copy changed. A
// person's own skills go in other folders there, or in the project's .loom/skills.
func installSkills() (string, error) {
	dst := filepath.Join(home(), "skills")
	h := sha256.New()
	fs.WalkDir(assets.Skills, "skills", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			raw, _ := assets.Skills.ReadFile(p)
			h.Write([]byte(p))
			h.Write(raw)
		}
		return nil
	})
	stamp := fmt.Sprintf("%x", h.Sum(nil))
	if old, _ := os.ReadFile(filepath.Join(dst, ".installed")); string(old) == stamp {
		return dst, nil
	}
	err := fs.WalkDir(assets.Skills, "skills", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dst, strings.TrimPrefix(p, "skills"))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		raw, _ := assets.Skills.ReadFile(p)
		return os.WriteFile(target, raw, 0o644)
	})
	if err != nil {
		return "", err
	}
	return dst, os.WriteFile(filepath.Join(dst, ".installed"), []byte(stamp), 0o644)
}

func home() string {
	if h := os.Getenv("LOOM_HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".loom")
}

func short(cwd string) string {
	return fmt.Sprintf("%s-%x", filepath.Base(cwd), sha256.Sum256([]byte(cwd)))[:len(filepath.Base(cwd))+7]
}

func lastSession(cwd string) string {
	dirs, _ := filepath.Glob(filepath.Join(home(), "sessions", "*-"+short(cwd)))
	sort.Strings(dirs)
	if len(dirs) == 0 {
		return ""
	}
	return dirs[len(dirs)-1]
}

func listSessions() {
	dirs, _ := filepath.Glob(filepath.Join(home(), "sessions", "*"))
	sort.Strings(dirs)
	for _, d := range dirs {
		raw, _ := os.ReadFile(filepath.Join(d, "log", "manifest.json"))
		fmt.Printf("%s\n  %s\n", d, strings.Join(strings.Fields(string(raw)), " "))
	}
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " …"
	}
	if len(s) > 100 {
		s = s[:100] + "…"
	}
	return s
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "loom:", err)
	os.Exit(1)
}
