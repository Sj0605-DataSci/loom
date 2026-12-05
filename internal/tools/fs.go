package tools

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// FSProbe says what this machine can mount, so the model can choose (or ask the person) instead of the harness
// deciding: a FUSE mount of MCP servers (mcpfs), an object store (s3fs, mountpoint-s3, rclone), or nothing.
type FSProbe struct {
	OS, Arch    string
	DevFuse     bool
	Bins        map[string]string
	MacFUSE     bool
	InContainer bool
}

func ProbeFS() FSProbe {
	p := FSProbe{OS: runtime.GOOS, Arch: runtime.GOARCH, Bins: map[string]string{}}
	_, err := os.Stat("/dev/fuse")
	p.DevFuse = err == nil
	for _, b := range []string{"mcpfs-fusefs", "fusermount3", "s3fs", "mount-s3", "rclone", "gcsfuse", "juicefs",
		"modal", "docker"} {
		if path, err := exec.LookPath(b); err == nil {
			p.Bins[b] = path
		}
	}
	if p.OS == "darwin" {
		_, e1 := os.Stat("/Library/Filesystems/macfuse.fs")
		_, e2 := os.Stat("/Library/Filesystems/fuse-t.fs")
		p.MacFUSE = e1 == nil || e2 == nil
	}
	_, err = os.Stat("/.dockerenv")
	p.InContainer = err == nil
	return p
}

// Line is the one-line summary put in the session's environment block.
func (p FSProbe) Line() string {
	var have []string
	for b := range p.Bins {
		have = append(have, b)
	}
	fuse := "no FUSE"
	switch {
	case p.DevFuse:
		fuse = "/dev/fuse present"
	case p.MacFUSE:
		fuse = "macFUSE/FUSE-T installed"
	}
	return fmt.Sprintf("%s/%s, %s; mount tools on PATH: %s (details: loom tool fs)", p.OS, p.Arch, fuse,
		orNone(strings.Join(sortStrings(have), ", ")))
}

func (p FSProbe) Report() string {
	var b strings.Builder
	fmt.Fprintf(&b, "platform: %s/%s%s\n", p.OS, p.Arch, map[bool]string{true: " (container)", false: ""}[p.InContainer])
	fmt.Fprintf(&b, "/dev/fuse: %v\n", p.DevFuse)
	if p.OS == "darwin" {
		fmt.Fprintf(&b, "macFUSE or FUSE-T: %v\n", p.MacFUSE)
	}
	for _, k := range sortStrings(keys(p.Bins)) {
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

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func sortStrings(s []string) []string {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
	return s
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
