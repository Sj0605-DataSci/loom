package tools

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	arxivID  = regexp.MustCompile(`^(arXiv:)?(\d{4}\.\d{4,5}(v\d+)?|[a-z\-]+/\d{7})$`)
	unsafeCh = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

func runPDF(env Env, args []string) error {
	fs := flag.NewFlagSet("pdf", flag.ContinueOnError)
	out := fs.String("out", "papers", "directory for the PDF and its text")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("pdf: give one arXiv id, S2 id or URL")
	}
	id := rest[0]
	src, err := resolvePDF(env, id)
	if err != nil {
		return err
	}
	data, err := download(env, src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	file := filepath.Join(*out, fileName(id)+".pdf")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(env.Stderr, "saved %s (%d KB) from %s\n", file, len(data)/1024, src)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		fmt.Fprintln(env.Stderr, "pdftotext not found (poppler): the PDF was saved; extract its text another way")
		return nil
	}
	txt := strings.TrimSuffix(file, ".pdf") + ".txt"
	if err := exec.CommandContext(env.Ctx, "pdftotext", "-layout", file, txt).Run(); err != nil {
		return fmt.Errorf("pdftotext: %w", err)
	}
	fmt.Fprintf(env.Stderr, "text: %s\n", txt)
	f, err := os.Open(txt)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(env.Stdout, f)
	return err
}

// resolvePDF turns an arXiv id, a Semantic Scholar id or a URL into a PDF URL.
func resolvePDF(env Env, id string) (string, error) {
	switch {
	case arxivID.MatchString(id):
		return "https://arxiv.org/pdf/" + strings.TrimPrefix(id, "arXiv:"), nil
	case strings.HasPrefix(id, "http://"), strings.HasPrefix(id, "https://"):
		return id, nil
	}
	var p paper
	if err := newS2(env).get("/paper/"+url.PathEscape(id), url.Values{"fields": {"openAccessPdf,externalIds"}},
		&p); err != nil {
		return "", err
	}
	if u := p.pdfURL(); u != "" {
		return u, nil
	}
	return "", fmt.Errorf("no open-access PDF known for %s", id)
}

func download(env Env, src string) ([]byte, error) {
	resp, err := env.get(src)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 || !bytes.HasPrefix(data, []byte("%PDF")) {
		return nil, fmt.Errorf("%s did not return a PDF (HTTP %d, %d bytes)", src, resp.StatusCode, len(data))
	}
	return data, nil
}

func fileName(id string) string {
	name := unsafeCh.ReplaceAllString(strings.TrimPrefix(id, "arXiv:"), "_")
	if len(name) > 60 {
		name = name[len(name)-60:]
	}
	return name
}
