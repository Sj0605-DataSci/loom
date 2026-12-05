// Package provider sends a transcript to a model API. The transcript has one format on disk, the one the model edits:
// Anthropic-style messages ({"role", "content": [blocks]}), translated here for other APIs.
package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Block = map[string]any

type Item struct {
	Role    string  `json:"role"`
	Content []Block `json:"content"`
}

type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"input_schema"`
}

type Request struct {
	Model     string
	System    string
	Items     []Item
	Tools     []Tool
	MaxTokens int
	Effort    string // thinking effort, where the API takes one
}

type Usage struct {
	Input, CacheRead, CacheWrite, Output int
}

// Context is the size of the prompt the model just read.
func (u Usage) Context() int { return u.Input + u.CacheRead + u.CacheWrite }

type Response struct {
	Content    []Block // canonical blocks: text, tool_use, thinking
	StopReason string  // end_turn | tool_use | max_tokens | refusal
	Usage      Usage
}

type Provider interface {
	Call(ctx context.Context, req Request) (*Response, error)
}

// APIError is an HTTP error from the model API.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.Status, truncate(e.Body, 2000))
}

func (e *APIError) Retryable() bool {
	return e.Status == 408 || e.Status == 409 || e.Status == 429 || e.Status >= 500
}

func New(kind, base, key string) (Provider, error) {
	switch kind {
	case "anthropic":
		if base == "" {
			base = "https://api.anthropic.com/v1"
		}
		return &Anthropic{Base: base, Key: key}, nil
	case "openai-chat", "openai", "ollama":
		if base == "" {
			base = "https://api.openai.com/v1"
		}
		return &OpenAIChat{Base: base, Key: key}, nil
	}
	return nil, fmt.Errorf("unknown provider %q (anthropic | openai-chat)", kind)
}

var client = &http.Client{Timeout: 15 * time.Minute}

// post sends JSON and retries what a retry can fix: rate limits, overload, a dropped connection.
func post(ctx context.Context, url string, headers map[string]string, body any) ([]byte, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	var last error
	for attempt := 0; attempt < 6; attempt++ {
		if attempt > 0 {
			wait := time.Duration(1<<attempt) * time.Second
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
		}
		req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		req.Header.Set("content-type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			last = err
			continue
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			last = err
			continue
		}
		if resp.StatusCode >= 300 {
			last = &APIError{Status: resp.StatusCode, Body: string(data)}
			if last.(*APIError).Retryable() {
				continue
			}
			return nil, last
		}
		return data, nil
	}
	return nil, last
}

// imageSource resolves an image block for sending. The model adds images by path ({"type":"image","path":...});
// the bytes are read at send time so the transcript stays small and editable.
func imageSource(b Block) (mediaType, data string, err error) {
	if src, ok := b["source"].(map[string]any); ok {
		mt, _ := src["media_type"].(string)
		d, _ := src["data"].(string)
		return mt, d, nil
	}
	p, _ := b["path"].(string)
	if p == "" {
		return "", "", fmt.Errorf("image block has neither path nor source")
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return "", "", err
	}
	mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(p)))
	if mt == "" {
		mt = http.DetectContentType(raw)
	}
	return mt, base64.StdEncoding.EncodeToString(raw), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func str(v any) string { s, _ := v.(string); return s }

func num(v any) int {
	f, _ := v.(float64)
	return int(f)
}
