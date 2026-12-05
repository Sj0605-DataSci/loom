package provider

import (
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// image is an image block resolved for sending.
type image struct {
	MediaType string
	Data      string // base64
}

// resolveImage reads an image block. The model adds images by path ({"type": "image", "path": ...}); the bytes are
// read at send time so the transcript stays small and editable. A block with a base64 source is used as is.
func resolveImage(b Block) (image, error) {
	if src, ok := b["source"].(map[string]any); ok {
		return image{MediaType: str(src["media_type"]), Data: str(src["data"])}, nil
	}
	path := str(b["path"])
	if path == "" {
		return image{}, errors.New("image block has neither path nor source")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return image{}, err
	}
	mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if mt == "" {
		mt = http.DetectContentType(raw)
	}
	return image{MediaType: mt, Data: base64.StdEncoding.EncodeToString(raw)}, nil
}

// unreadable stands in for an image that could not be read, so one bad path does not fail the whole request.
func unreadable(err error) Block {
	return Block{"type": "text", "text": fmt.Sprintf("[image could not be read: %v]", err)}
}
