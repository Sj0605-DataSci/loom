package tools

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
)

// FSProbe says what this machine can mount, so the model chooses (or asks the person) instead of the harness
// deciding: MCP servers as files (mcpfs), an object store (s3fs, mountpoint-s3, rclone, gcsfuse), or nothing.
type FSProbe struct {
	OS, Arch    string
	DevFuse     bool
	MacFUSE     bool
	InContainer bool
	Bins        map[string]string // tool name -> path
}

var mountTools = []string{"mcpfs-fusefs", "fusermount3", "s3fs", "mount-s3", "rclone", "gcsfuse", "juicefs",
	"modal", "docker"}

func ProbeFS() FSProbe {
	p := FSProbe{OS: runtime.GOOS, Arch: runtime.GOARCH, Bins: map[string]string{},
		DevFuse: exists("/dev/fuse"), InContainer: exists("/.dockerenv")}
	for _, b := range mountTools {
		if path, err := exec.LookPath(b); err == nil {
			p.Bins[b] = path
		}
	}
	if p.OS == "darwin" {
		p.MacFUSE = exists("/Library/Filesystems/macfuse.fs") || exists("/Library/Filesystems/fuse-t.fs")
	}
	return p
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Line is the one-line summary in a session's environment block.
func (p FSProbe) Line() string {
	fuse := "no FUSE"
	switch {
	case p.DevFuse:
		fuse = "/dev/fuse present"
	case p.MacFUSE:
		fuse = "macFUSE/FUSE-T installed"
	}
	have := slices.Sorted(maps.Keys(p.Bins))
	if len(have) == 0 {
		have = []string{"none"}
	}
	return fmt.Sprintf("%s/%s, %s; mount tools on PATH: %s (details: loom tool fs)", p.OS, p.Arch, fuse,
		strings.Join(have, ", "))
}

func (p FSProbe) Report() string {
	var b strings.Builder
	container := ""
	if p.InContainer {
		container = " (container)"
	}
	fmt.Fprintf(&b, "platform: %s/%s%s\n/dev/fuse: %v\n", p.OS, p.Arch, container, p.DevFuse)
	if p.OS == "darwin" {
		fmt.Fprintf(&b, "macFUSE or FUSE-T: %v\n", p.MacFUSE)
	}
	for _, k := range slices.Sorted(maps.Keys(p.Bins)) {
		fmt.Fprintf(&b, "%s: %s\n", k, p.Bins[k])
	}
	b.WriteString("\nOptions:\n")
	switch {
	case p.OS == "linux" && p.DevFuse:
		b.WriteString("- MCP servers as files: mcpfs-fusefs mount <https://server/mcp | stdio://> <dir> [-- cmd]\n" +
			"  (build: github.com/openai/mcpfs, cargo build --release; needs fusermount3)\n" +
			"- S3/GCS buckets: mount-s3 BUCKET DIR, s3fs BUCKET DIR, gcsfuse BUCKET DIR, rclone mount REMOTE: DIR\n")
	case p.OS == "linux":
		b.WriteString("- no /dev/fuse: in a container, run it with --device /dev/fuse --cap-add SYS_ADMIN, or use\n" +
			"  rclone copy / aws s3 sync instead of a mount\n")
	case p.OS == "darwin":
		b.WriteString("- mcpfs is Linux only: run it on the Linux machine or in a Linux VM/container, or call MCP\n" +
			"  servers directly\n" +
			"- buckets: rclone mount (needs macFUSE or FUSE-T) or rclone copy / aws s3 sync without a mount\n")
	}
	b.WriteString("- Modal: modal volume get/put VOLUME PATH for datasets, checkpoints and run logs\n")
	return b.String()
}

func runFS(env Env, _ []string) error {
	_, err := fmt.Fprint(env.Stdout, ProbeFS().Report())
	return err
}
