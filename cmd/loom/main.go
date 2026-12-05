// loom is a research harness: FreeHand's design (one bash tool, a context the model edits, a meter) with
// NoteWeave's research prompts as skills and its tools as commands.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"github.com/Sj0605-DataSci/loom/internal/agent"
	"github.com/Sj0605-DataSci/loom/internal/tools"
	"github.com/Sj0605-DataSci/loom/internal/tui"
	"github.com/Sj0605-DataSci/loom/internal/workspace"
)

var version = "0.2.0" // set at build time: -ldflags "-X main.version=..."

const usage = `loom: a research agent harness

  loom [flags]                 interactive session in this directory
  loom -p TASK [flags]         headless: activity on stderr, the final reply on stdout
  loom -c [flags]              continue the last session in this directory
  loom tool ...                research commands (papers, pdf, datasets, fs, traces)
  loom eval SUITE [flags]      run an eval suite
  loom improve SUITE [flags]   improve the system prompt against an eval suite
  loom modal [flags] -- TASK   run headless in a Modal container (GPU optional)
  loom sessions                list sessions
  loom version
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "tool":
			return tools.Main(toolsEnv(), args[1:])
		case "eval":
			return exit(evalCmd(args[1:]))
		case "improve":
			return exit(improveCmd(args[1:]))
		case "modal":
			return exit(modalCmd(args[1:]))
		case "sessions":
			sessionsCmd()
			return 0
		case "version":
			fmt.Println("loom", version)
			return 0
		case "help", "-h", "--help":
			fmt.Print(usage)
			return 0
		}
	}
	return exit(agentCmd(args))
}

func exit(err error) int {
	if err == nil {
		return 0
	}
	var e exitCode
	if errors.As(err, &e) {
		return int(e)
	}
	fmt.Fprintln(os.Stderr, "loom:", err)
	return 1
}

// exitCode ends the process with a code and no message: the reason was already shown.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit %d", int(e)) }

func agentCmd(args []string) error {
	fs := flag.NewFlagSet("loom", flag.ContinueOnError)
	task := fs.String("p", "", "run this task headless")
	cont := fs.Bool("c", false, "continue the last session in this directory")
	plain := fs.Bool("plain", false, "a line-based prompt instead of the full-screen interface")
	var mf modelFlags
	mf.register(fs)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage+"\nflags:\n"); fs.PrintDefaults() }
	if err := fs.Parse(args); err != nil {
		return exitCode(2)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	dir := workspace.NewSessionDir(cwd)
	if *cont {
		if dir = workspace.LastSession(cwd); dir == "" {
			return fmt.Errorf("no earlier session in %s", cwd)
		}
	}
	full := *task == "" && !*plain && isTerminal(os.Stdin) && isTerminal(os.Stdout)
	var display agent.Observer
	bridge := &tui.Bridge{}
	switch {
	case full:
		display = bridge
	case *task != "":
		display = newTerminal(os.Stderr)
	default:
		display = newTerminal(os.Stdout)
	}
	s, err := openSession(sessionSpec{Dir: dir, Config: mf.config(cwd), Display: display,
		OnContext: contextFor(cwd)})
	if err != nil {
		return err
	}
	defer s.Close()
	switch {
	case *task != "":
		return headless(s, *task)
	case full:
		return tui.Run(s, bridge, tui.Info{Version: version, Model: s.Cfg.Model, Provider: s.Cfg.Provider,
			Cwd: cwd, Session: filepath.Base(s.Dir())})
	}
	return repl(s)
}

func headless(s *session, task string) error {
	if err := s.Submit(task); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	status, reply := s.Run(ctx)
	fmt.Fprintf(os.Stderr, "[%s] session: %s\n", status, s.Dir())
	fmt.Println(reply)
	if status != agent.StatusDone {
		return exitCode(1)
	}
	return nil
}

func repl(s *session) error {
	fmt.Printf("loom %s · %s via %s · %s\n", version, s.Cfg.Model, s.Cfg.Provider, filepath.Base(s.Dir()))
	fmt.Println(`End a line with \ to continue it. /status shows the meter. Ctrl-C interrupts a turn, Ctrl-D exits.`)
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<24)
	for {
		text, ok := readMessage(in)
		if !ok {
			fmt.Println()
			return in.Err()
		}
		switch text {
		case "":
			continue
		case "/exit", "/quit":
			return nil
		case "/status":
			fmt.Println(s.Meta.StatusLine(s.Cfg.ContextWindow))
			continue
		}
		if err := s.Submit(text); err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		status, _ := s.Run(ctx)
		stop()
		if status != agent.StatusDone {
			fmt.Printf("[%s]\n", status)
		}
	}
}

// readMessage reads one message; a line ending in \ continues it.
func readMessage(in *bufio.Scanner) (string, bool) {
	fmt.Print("\n› ")
	var lines []string
	for in.Scan() {
		l := in.Text()
		if cont, ok := strings.CutSuffix(l, `\`); ok {
			lines = append(lines, cont)
			fmt.Print("  ")
			continue
		}
		lines = append(lines, l)
		return strings.TrimSpace(strings.Join(lines, "\n")), true
	}
	return "", false
}

func isTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

func sessionsCmd() {
	for _, d := range workspace.Sessions() {
		var m agent.Manifest
		s := &agent.Store{Dir: d}
		if ok, err := s.Load("log/manifest.json", &m); !ok || err != nil {
			fmt.Println(d)
			continue
		}
		fmt.Printf("%s\n  %s %s · %d turns · $%.2f · %s\n", d, m.Status, m.Model, m.Turn, m.CostUSD,
			m.Updated.Format("2006-01-02 15:04"))
	}
}
