// Package modal runs loom headless in a Modal container: optional GPU, a persistent Volume for sessions
// (/root/.loom), and the API keys of this machine passed as a Modal secret.
package modal

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"text/template"
)

//go:embed app.py.tmpl
var appTemplate string

var tmpl = template.Must(template.New("app").Parse(appTemplate))

// Options describe one remote run.
type Options struct {
	Task     string
	Args     []string // extra loom flags, e.g. --model
	Binary   string   // a linux/amd64 loom binary
	Workdir  string   // local directory uploaded as the working directory; "" = empty
	GPU      string   // e.g. "A100", "H100", "L4"; "" = CPU only
	TimeoutS int      // 0 = 4 hours
	Volume   string   // "" = loom-sessions
	Pip      []string // Python packages for the agent to use, e.g. torch, unsloth
	EnvKeys  []string // environment variables copied into the container when set here
}

// DefaultEnvKeys are the credentials and settings loom and its tools read.
var DefaultEnvKeys = []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "HF_TOKEN", "OPENROUTER_API_KEY", "S2_API_KEY",
	"TAVILY_API_KEY", "OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_HEADERS", "OTEL_SERVICE_NAME"}

// Render writes the Modal app for o.
func Render(o Options, path string) error {
	if o.Binary == "" {
		return errors.New("no linux loom binary: build one with `make linux`, or set LOOM_LINUX_BIN")
	}
	bin, err := filepath.Abs(o.Binary)
	if err != nil {
		return err
	}
	env := map[string]string{}
	for _, k := range o.EnvKeys {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	data := map[string]string{
		"Task": py(o.Task), "Args": py(nonNil(o.Args)), "Binary": py(bin), "Pip": py(nonNil(o.Pip)),
		"GPU": "None", "Timeout": strconv.Itoa(o.TimeoutS), "Volume": py(o.Volume), "Env": py(env),
	}
	if o.GPU != "" {
		data["GPU"] = py(o.GPU)
	}
	if o.TimeoutS == 0 {
		data["Timeout"] = "14400"
	}
	if o.Volume == "" {
		data["Volume"] = py("loom-sessions")
	}
	if o.Workdir != "" {
		wd, err := filepath.Abs(o.Workdir)
		if err != nil {
			return err
		}
		data["Workdir"] = py(wd)
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := tmpl.Execute(f, data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Run renders the app and runs it with the modal CLI, streaming its output.
func Run(ctx context.Context, o Options) error {
	if _, err := exec.LookPath("modal"); err != nil {
		return errors.New("the modal CLI is not installed: pip install modal && modal setup")
	}
	dir, err := os.MkdirTemp("", "loom-modal-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir) // it holds the secrets' values
	app := filepath.Join(dir, "app.py")
	if err := Render(o, app); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "modal", "run", app)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// py renders a Go value as a Python literal. JSON strings, lists and objects of strings are valid Python.
func py(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err) // only strings, slices and maps of strings reach here
	}
	return string(raw)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
