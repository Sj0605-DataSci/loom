package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Sj0605-DataSci/loom/internal/provider"
)

// Store is a session directory: the files the loop reads and writes, and nothing about the loop itself.
type Store struct {
	Dir string
}

func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "log", "outputs"), 0o755); err != nil {
		return nil, fmt.Errorf("creating session %s: %w", dir, err)
	}
	return &Store{Dir: dir}, nil
}

func (s *Store) Path(name string) string { return filepath.Join(s.Dir, name) }

func (s *Store) TranscriptPath() string { return s.Path("transcript.json") }

func (s *Store) OutputPath(turn, call int) string {
	return s.Path(fmt.Sprintf("log/outputs/t%03d_c%d.txt", turn, call))
}

// Meta is meta.json: who the session is and its meter.
type Meta struct {
	ID      string    `json:"id"`
	Started time.Time `json:"started"`
	Status  Status    `json:"status"`
	Meter
}

type transcriptFile struct {
	Items []provider.Item `json:"items"`
}

// Transcript is what transcript.json holds, with the digest that tells an edit from the harness's own write.
type Transcript struct {
	Items []provider.Item
	Raw   []byte
	Sum   [32]byte
}

// ReadTranscript returns the file's transcript; a missing file is an empty transcript.
func (s *Store) ReadTranscript() (Transcript, error) {
	raw, err := os.ReadFile(s.TranscriptPath())
	if errors.Is(err, fs.ErrNotExist) {
		return Transcript{}, nil
	}
	if err != nil {
		return Transcript{}, err
	}
	t, err := parseTranscript(raw)
	return t, err
}

func parseTranscript(raw []byte) (Transcript, error) {
	var f transcriptFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return Transcript{Raw: raw, Sum: sha256.Sum256(raw)}, fmt.Errorf(`expected {"items": [...]}: %w`, err)
	}
	return Transcript{Items: f.Items, Raw: raw, Sum: sha256.Sum256(raw)}, nil
}

func (s *Store) WriteTranscript(items []provider.Item) (Transcript, error) {
	raw, err := writeJSON(s.TranscriptPath(), transcriptFile{Items: items})
	return Transcript{Items: items, Raw: raw, Sum: sha256.Sum256(raw)}, err
}

// Load reads path into v. A missing file leaves v as it is and reports false.
func (s *Store) Load(name string, v any) (bool, error) {
	raw, err := os.ReadFile(s.Path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return false, fmt.Errorf("%s: %w", name, err)
	}
	return true, nil
}

func (s *Store) Save(name string, v any) error {
	_, err := writeJSON(s.Path(name), v)
	return err
}

// ReadOrCreate returns the file's text, writing def first when the file does not exist.
func (s *Store) ReadOrCreate(name, def string) (string, error) {
	raw, err := os.ReadFile(s.Path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return def, os.WriteFile(s.Path(name), []byte(def), 0o644)
	}
	return string(raw), err
}

// writeJSON writes indented JSON atomically: a reader never sees half a file.
func writeJSON(path string, v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return nil, err
	}
	return buf.Bytes(), os.Rename(tmp, path)
}
