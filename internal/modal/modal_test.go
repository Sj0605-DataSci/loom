package modal

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderIsValidPython(t *testing.T) {
	t.Setenv("HF_TOKEN", "hf_x")
	app := filepath.Join(t.TempDir(), "app.py")
	err := Render(Options{Task: `say "hi"`, Args: []string{"--model", "hf/Qwen/Qwen3-8B"}, Binary: "/tmp/loom",
		GPU: "L4", Workdir: t.TempDir(), Pip: []string{"unsloth"}, EnvKeys: []string{"HF_TOKEN", "UNSET_KEY"}}, app)
	if err != nil {
		t.Fatal(err)
	}
	src, _ := os.ReadFile(app)
	for _, want := range []string{`gpu="L4"`, `"HF_TOKEN":"hf_x"`, `add_local_dir(`, `run.remote("say \"hi\""`} {
		if !strings.Contains(string(src), want) {
			t.Errorf("missing %s in\n%s", want, src)
		}
	}
	if strings.Contains(string(src), "UNSET_KEY") {
		t.Error("unset variable leaked")
	}
	if py, err := exec.LookPath("python3"); err == nil {
		if out, err := exec.Command(py, "-c", "import ast,sys; ast.parse(open(sys.argv[1]).read())", app).
			CombinedOutput(); err != nil {
			t.Fatalf("not valid Python: %s", out)
		}
	}
}
