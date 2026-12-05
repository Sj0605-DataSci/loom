// Package assets holds what ships inside the binary: the system prompt and the NoteWeave research skills.
package assets

import "embed"

//go:embed prompt.md
var Prompt string

//go:embed all:skills
var Skills embed.FS
