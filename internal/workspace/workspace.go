// Package workspace is loom's home on disk (~/.loom): sessions, installed skills, and the context block that opens
// a session.
package workspace

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Home is $LOOM_HOME, or ~/.loom.
func Home() string {
	if h := os.Getenv("LOOM_HOME"); h != "" {
		return h
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ".loom"
	}
	return filepath.Join(h, ".loom")
}

func SessionsDir() string { return filepath.Join(Home(), "sessions") }

// NewSessionDir names a new session for work in cwd: sortable by time, findable by directory.
func NewSessionDir(cwd string) string {
	return filepath.Join(SessionsDir(), time.Now().Format("20060102-150405.000")+"-"+tag(cwd))
}

// LastSession is the newest session started in cwd, or "".
func LastSession(cwd string) string {
	dirs, _ := filepath.Glob(filepath.Join(SessionsDir(), "*-"+tag(cwd)))
	if len(dirs) == 0 {
		return ""
	}
	sort.Strings(dirs)
	return dirs[len(dirs)-1]
}

// Sessions lists every session directory, oldest first.
func Sessions() []string {
	dirs, _ := filepath.Glob(filepath.Join(SessionsDir(), "*"))
	sort.Strings(dirs)
	return dirs
}

func tag(cwd string) string {
	return fmt.Sprintf("%s-%x", filepath.Base(cwd), sha256.Sum256([]byte(cwd)))[:len(filepath.Base(cwd))+7]
}
