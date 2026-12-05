package provider

import (
	"bufio"
	"bytes"
	"io"
)

// readSSE parses a server-sent event stream: "event:" and "data:" lines, events separated by a blank line.
// A data line of [DONE] (OpenAI) ends the stream.
func readSSE(r io.Reader, onEvent func(event string, data []byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 64*1024*1024)
	var event string
	var data bytes.Buffer
	flush := func() error {
		defer func() { event = ""; data.Reset() }()
		if data.Len() == 0 {
			return nil
		}
		return onEvent(event, data.Bytes())
	}
	for sc.Scan() {
		line := sc.Bytes()
		switch {
		case len(line) == 0:
			if err := flush(); err != nil {
				return err
			}
		case bytes.HasPrefix(line, []byte("event:")):
			event = string(bytes.TrimSpace(line[6:]))
		case bytes.HasPrefix(line, []byte("data:")):
			d := bytes.TrimSpace(line[5:])
			if string(d) == "[DONE]" {
				return flush()
			}
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.Write(d)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return flush()
}
