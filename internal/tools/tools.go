// Package tools holds the research commands the model runs through bash: `loom tool <name> ...`. They are commands,
// not model tools, so the model sees one bash tool and discovers these with --help, as it would any CLI.
package tools

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

// Env is what a command reads and writes; injected so tests and other front ends can supply their own.
type Env struct {
	Ctx            context.Context
	Stdout, Stderr io.Writer
	HTTP           *http.Client
	Getenv         func(string) string
}

// Command is one `loom tool` subcommand.
type Command struct {
	Name  string
	Usage [][2]string // {"args", "what it does"} per form
	Run   func(env Env, args []string) error
}

// Commands are the research commands, in help order.
var Commands = []Command{
	{"papers", [][2]string{
		{"papers search --query Q [--limit N] [--json]", "search Semantic Scholar (S2_API_KEY optional)"},
		{"papers bibtex ID...", "BibTeX for papers (S2 id, arXiv:ID, DOI:ID)"}}, runPapers},
	{"pdf", [][2]string{{"pdf ID|URL [--out DIR]",
		"download a paper (arXiv id, S2 id or URL) and print its text (pdftotext)"}}, runPDF},
	{"datasets", [][2]string{{"datasets --query Q [--limit N]",
		"search Hugging Face datasets; Kaggle too with TAVILY_API_KEY"}}, runDatasets},
	{"fs", [][2]string{{"fs", "what this machine can mount (FUSE, mcpfs, S3, Modal) and how"}}, runFS},
	{"traces", [][2]string{{"traces [--out FILE] [--status S] [--model M]",
		"export sessions as chat JSONL for fine-tuning (Unsloth, TRL)"}}, runTraces},
}

func usage() string {
	var b strings.Builder
	b.WriteString("loom tool: research commands\n\n")
	w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', 0)
	for _, c := range Commands {
		for _, u := range c.Usage {
			fmt.Fprintf(w, "  loom tool %s\t%s\n", u[0], u[1])
		}
	}
	w.Flush()
	return b.String()
}

// Main runs one command and returns the process exit code.
func Main(env Env, args []string) int {
	if len(args) == 0 || slices.Contains([]string{"-h", "--help", "help"}, args[0]) {
		fmt.Fprint(env.Stdout, usage())
		return 0
	}
	i := slices.IndexFunc(Commands, func(c Command) bool { return c.Name == args[0] })
	if i < 0 {
		fmt.Fprintf(env.Stderr, "unknown tool %q\n\n%s", args[0], usage())
		return 2
	}
	if err := Commands[i].Run(env, args[1:]); err != nil {
		fmt.Fprintln(env.Stderr, "error:", err)
		return 1
	}
	return 0
}

// DefaultHTTP is the client commands use unless Env supplies one.
var DefaultHTTP = &http.Client{Timeout: 2 * time.Minute}

// get fetches u with the command's context.
func (env Env) get(u string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(env.Ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	return env.HTTP.Do(req)
}

// parse parses flags that may come before or after positional arguments, returning the positionals.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return rest, nil
		}
		rest = append(rest, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// query is the --query flag, or the positional words when it is empty.
func query(flagValue string, rest []string) (string, error) {
	q := strings.TrimSpace(flagValue)
	if q == "" {
		q = strings.Join(rest, " ")
	}
	if q == "" {
		return "", errors.New("give a query: --query Q")
	}
	return q, nil
}
