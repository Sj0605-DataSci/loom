package tools

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

func runPapers(env Env, args []string) error {
	if len(args) == 0 {
		return errors.New("papers: search | bibtex")
	}
	c := newS2(env)
	switch args[0] {
	case "search":
		return searchPapers(env, c, args[1:])
	case "bibtex":
		return bibtex(env, c, args[1:])
	}
	return fmt.Errorf("papers: unknown command %q", args[0])
}

func searchPapers(env Env, c *s2, args []string) error {
	fs := flag.NewFlagSet("papers search", flag.ContinueOnError)
	q := fs.String("query", "", "search query")
	limit := fs.Int("limit", 10, "results")
	asJSON := fs.Bool("json", false, "raw JSON")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	text, err := query(*q, rest)
	if err != nil {
		return err
	}
	// S2's relevance search does best with short queries; NoteWeave kept the first eight words.
	if w := strings.Fields(text); len(w) > 8 {
		text = strings.Join(w[:8], " ")
	}
	var r struct {
		Data []paper `json:"data"`
	}
	if err := c.get("/paper/search", url.Values{"query": {text}, "limit": {strconv.Itoa(*limit)},
		"fields": {paperFields}}, &r); err != nil {
		return err
	}
	sort.SliceStable(r.Data, func(i, j int) bool { return r.Data[i].Cites > r.Data[j].Cites })
	if *asJSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", " ")
		return enc.Encode(r.Data)
	}
	if len(r.Data) == 0 {
		fmt.Fprintln(env.Stdout, "No papers found.")
	}
	for i, p := range r.Data {
		writePaper(env.Stdout, i+1, p)
	}
	return nil
}

func bibtex(env Env, c *s2, ids []string) error {
	if len(ids) == 0 {
		return errors.New("papers bibtex: give at least one id")
	}
	for _, id := range ids {
		var r struct {
			Styles struct {
				Bibtex string `json:"bibtex"`
			} `json:"citationStyles"`
		}
		if err := c.get("/paper/"+url.PathEscape(id), url.Values{"fields": {"citationStyles"}}, &r); err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
		fmt.Fprintln(env.Stdout, r.Styles.Bibtex+"\n")
	}
	return nil
}

func writePaper(w io.Writer, n int, p paper) {
	names := make([]string, 0, len(p.Authors))
	for _, a := range p.Authors {
		names = append(names, a.Name)
	}
	if len(names) > 6 {
		names = append(names[:6], "et al.")
	}
	fmt.Fprintf(w, "%d: %s\n   Authors: %s\n", n, p.Title, strings.Join(names, ", "))
	switch {
	case p.Venue != "":
		fmt.Fprintf(w, "   Venue: %s (%d)\n", p.Venue, p.Year)
	case p.Year > 0:
		fmt.Fprintf(w, "   Year: %d\n", p.Year)
	}
	fmt.Fprintf(w, "   Citations: %d (influential: %d) | References: %d\n", p.Cites, p.Infl, p.Refs)
	if len(p.Fields) > 0 {
		fmt.Fprintf(w, "   Fields: %s\n", strings.Join(p.Fields, ", "))
	}
	if p.TLDR != nil && p.TLDR.Text != "" {
		fmt.Fprintf(w, "   TLDR: %s\n", p.TLDR.Text)
	} else if p.Abstract != "" {
		fmt.Fprintf(w, "   Abstract: %s\n", clip(p.Abstract, 300))
	}
	ids := []string{"S2:" + p.PaperID}
	if ax := p.arxiv(); ax != "" {
		ids = append(ids, "arXiv:"+ax)
	}
	if doi, ok := p.External["DOI"].(string); ok {
		ids = append(ids, "DOI:"+doi)
	}
	fmt.Fprintf(w, "   IDs: %s\n", strings.Join(ids, " "))
	if u := p.pdfURL(); u != "" {
		fmt.Fprintf(w, "   PDF: %s\n", u)
	}
	fmt.Fprintln(w)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
