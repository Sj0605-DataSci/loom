package workspace

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Skill is a folder with a SKILL.md whose front matter has a description.
type Skill struct {
	Name, Description, Path string
}

// InstallSkills copies the skills in src (rooted at root) to dst, only when they changed since the last install.
func InstallSkills(src fs.FS, root, dst string) error {
	stamp, err := digest(src, root)
	if err != nil {
		return err
	}
	stampFile := filepath.Join(dst, ".installed")
	if old, _ := os.ReadFile(stampFile); string(old) == stamp {
		return nil
	}
	err = fs.WalkDir(src, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dst, strings.TrimPrefix(p, root))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		raw, err := fs.ReadFile(src, p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o644)
	})
	if err != nil {
		return fmt.Errorf("installing skills: %w", err)
	}
	return os.WriteFile(stampFile, []byte(stamp), 0o644)
}

func digest(src fs.FS, root string) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(src, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(src, p)
		h.Write([]byte(p))
		h.Write(raw)
		return err
	})
	return hex.EncodeToString(h.Sum(nil)), err
}

// ListSkills finds the skills in dirs; a missing dir has none.
func ListSkills(dirs ...string) []Skill {
	var out []Skill
	for _, d := range dirs {
		files, _ := filepath.Glob(filepath.Join(d, "*", "SKILL.md"))
		for _, f := range files {
			if desc := frontMatter(f, "description"); desc != "" {
				out = append(out, Skill{Name: filepath.Base(filepath.Dir(f)), Description: desc, Path: f})
			}
		}
	}
	return out
}

func frontMatter(path, key string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), key+":"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
