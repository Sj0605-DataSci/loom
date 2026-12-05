// Package tools holds the research commands the model runs through bash: `loom tool <name> ...`. They are commands,
// not model tools, so the model sees one bash tool and discovers these with --help, as it would any CLI.
package tools

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const usage = `loom tool: research commands

  loom tool papers search --query Q [--limit N] [--json]   search Semantic Scholar (S2_API_KEY optional)
  loom tool papers bibtex ID...                            BibTeX for papers (S2 id, arXiv:ID, DOI:ID)
  loom tool pdf ID|URL [--out DIR]                         download a paper PDF (arXiv id, S2 id or URL) and
                                                           print its text (needs pdftotext; else only saves it)
  loom tool datasets --query Q [--limit N]                 search Hugging Face datasets (and Kaggle via Tavily
                                                           when TAVILY_API_KEY is set)
  loom tool fs                                             what filesystems this machine can mount (FUSE, mcpfs,
                                                           S3) and how
`

func Main(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Print(usage)
		return 0
	}
	var err error
	switch args[0] {
	case "papers":
		err = papers(args[1:])
	case "pdf":
		err = pdf(args[1:])
	case "datasets":
		err = datasets(args[1:])
	case "fs":
		fmt.Print(ProbeFS().Report())
	default:
		err = fmt.Errorf("unknown tool %q\n\n%s", args[0], usage)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	return 0
}

var httpc = &http.Client{Timeout: 120 * time.Second}

const s2 = "https://api.semanticscholar.org/graph/v1"
const s2Fields = "title,authors,venue,year,abstract,citationCount,referenceCount,influentialCitationCount," +
	"isOpenAccess,openAccessPdf,fieldsOfStudy,publicationDate,tldr,url,externalIds"

// s2Get calls Semantic Scholar: one request per second without a key, with backoff on 429, and without the key
// when the key is refused.
func s2Get(path string, q url.Values) ([]byte, error) {
	key := os.Getenv("S2_API_KEY")
	var last error
	for attempt := 0; attempt < 5; attempt++ {
		time.Sleep(1100 * time.Millisecond)
		req, _ := http.NewRequest("GET", s2+path+"?"+q.Encode(), nil)
		if key != "" {
			req.Header.Set("x-api-key", key)
		}
		resp, err := httpc.Do(req)
		if err != nil {
			last = err
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		switch {
		case resp.StatusCode == 429:
			last = fmt.Errorf("rate limited by Semantic Scholar")
			time.Sleep(time.Duration(10*(attempt+1)) * time.Second)
			continue
		case resp.StatusCode == 403 && key != "":
			key = ""
			continue
		case resp.StatusCode >= 300:
			return nil, fmt.Errorf("Semantic Scholar HTTP %d: %s", resp.StatusCode, body)
		}
		return body, nil
	}
	return nil, last
}

type paper struct {
	PaperID string `json:"paperId"`
	Title   string `json:"title"`
	Authors []struct {
		Name string `json:"name"`
	} `json:"authors"`
	Venue    string   `json:"venue"`
	Year     int      `json:"year"`
	Abstract string   `json:"abstract"`
	Cites    int      `json:"citationCount"`
	Refs     int      `json:"referenceCount"`
	Infl     int      `json:"influentialCitationCount"`
	PubDate  string   `json:"publicationDate"`
	Fields   []string `json:"fieldsOfStudy"`
	URL      string   `json:"url"`
	TLDR     *struct {
		Text string `json:"text"`
	} `json:"tldr"`
	OpenPDF *struct {
		URL string `json:"url"`
	} `json:"openAccessPdf"`
	External map[string]any `json:"externalIds"`
}

func papers(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("papers: search | bibtex")
	}
	switch args[0] {
	case "search":
		fs := flag.NewFlagSet("papers search", flag.ContinueOnError)
		query := fs.String("query", "", "search query")
		limit := fs.Int("limit", 10, "results")
		asJSON := fs.Bool("json", false, "raw JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *query == "" {
			*query = strings.Join(fs.Args(), " ")
		}
		// S2's relevance search does best with short queries; NoteWeave kept the first eight words.
		if w := strings.Fields(*query); len(w) > 8 {
			*query = strings.Join(w[:8], " ")
		}
		body, err := s2Get("/paper/search", url.Values{"query": {*query}, "limit": {fmt.Sprint(*limit)},
			"fields": {s2Fields}})
		if err != nil {
			return err
		}
		var r struct {
			Data []paper `json:"data"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return err
		}
		sort.SliceStable(r.Data, func(i, j int) bool { return r.Data[i].Cites > r.Data[j].Cites })
		if *asJSON {
			out, _ := json.MarshalIndent(r.Data, "", " ")
			fmt.Println(string(out))
			return nil
		}
		if len(r.Data) == 0 {
			fmt.Println("No papers found.")
		}
		for i, p := range r.Data {
			fmt.Print(formatPaper(i+1, p))
		}
	case "bibtex":
		for _, id := range args[1:] {
			body, err := s2Get("/paper/"+url.PathEscape(id), url.Values{"fields": {"citationStyles"}})
			if err != nil {
				return err
			}
			var r struct {
				Styles struct {
					Bibtex string `json:"bibtex"`
				} `json:"citationStyles"`
			}
			json.Unmarshal(body, &r)
			fmt.Println(r.Styles.Bibtex + "\n")
		}
	default:
		return fmt.Errorf("papers: unknown command %q", args[0])
	}
	return nil
}

func formatPaper(n int, p paper) string {
	var b strings.Builder
	names := make([]string, 0, len(p.Authors))
	for _, a := range p.Authors {
		names = append(names, a.Name)
	}
	if len(names) > 6 {
		names = append(names[:6], "et al.")
	}
	fmt.Fprintf(&b, "%d: %s\n   Authors: %s\n", n, p.Title, strings.Join(names, ", "))
	if p.Venue != "" {
		fmt.Fprintf(&b, "   Venue: %s (%d)\n", p.Venue, p.Year)
	} else if p.Year > 0 {
		fmt.Fprintf(&b, "   Year: %d\n", p.Year)
	}
	fmt.Fprintf(&b, "   Citations: %d (influential: %d) | References: %d\n", p.Cites, p.Infl, p.Refs)
	if len(p.Fields) > 0 {
		fmt.Fprintf(&b, "   Fields: %s\n", strings.Join(p.Fields, ", "))
	}
	if p.TLDR != nil && p.TLDR.Text != "" {
		fmt.Fprintf(&b, "   TLDR: %s\n", p.TLDR.Text)
	} else if p.Abstract != "" {
		a := p.Abstract
		if len(a) > 300 {
			a = a[:300] + "…"
		}
		fmt.Fprintf(&b, "   Abstract: %s\n", a)
	}
	ids := []string{"S2:" + p.PaperID}
	if ax, ok := p.External["ArXiv"].(string); ok {
		ids = append(ids, "arXiv:"+ax)
	}
	if doi, ok := p.External["DOI"].(string); ok {
		ids = append(ids, "DOI:"+doi)
	}
	fmt.Fprintf(&b, "   IDs: %s\n", strings.Join(ids, " "))
	if p.OpenPDF != nil && p.OpenPDF.URL != "" {
		fmt.Fprintf(&b, "   PDF: %s\n", p.OpenPDF.URL)
	}
	return b.String() + "\n"
}

var arxivID = regexp.MustCompile(`^(arXiv:)?(\d{4}\.\d{4,5}(v\d+)?|[a-z\-]+/\d{7})$`)

func pdf(args []string) error {
	fs := flag.NewFlagSet("pdf", flag.ContinueOnError)
	out := fs.String("out", "papers", "directory for the PDF and its text")
	// flags may follow the id
	var ids []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		ids, args = append(ids, fs.Arg(0)), fs.Args()[1:]
	}
	if len(ids) != 1 {
		return fmt.Errorf("pdf: give one arXiv id, S2 id or URL")
	}
	id, src := ids[0], ids[0]
	switch {
	case arxivID.MatchString(id):
		src = "https://arxiv.org/pdf/" + strings.TrimPrefix(id, "arXiv:")
	case !strings.HasPrefix(id, "http"):
		body, err := s2Get("/paper/"+url.PathEscape(id), url.Values{"fields": {"title,openAccessPdf,externalIds"}})
		if err != nil {
			return err
		}
		var p paper
		json.Unmarshal(body, &p)
		if ax, ok := p.External["ArXiv"].(string); ok {
			src = "https://arxiv.org/pdf/" + ax
		} else if p.OpenPDF != nil && p.OpenPDF.URL != "" {
			src = p.OpenPDF.URL
		} else {
			return fmt.Errorf("no open-access PDF known for %s", id)
		}
	}
	resp, err := httpc.Get(src)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 || len(data) < 1000 || !strings.HasPrefix(string(data[:min(5, len(data))]), "%PDF") {
		return fmt.Errorf("%s did not return a PDF (HTTP %d, %d bytes)", src, resp.StatusCode, len(data))
	}
	os.MkdirAll(*out, 0o755)
	name := regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(strings.TrimPrefix(id, "arXiv:"), "_")
	if len(name) > 60 {
		name = name[len(name)-60:]
	}
	file := filepath.Join(*out, name+".pdf")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "saved %s (%d KB) from %s\n", file, len(data)/1024, src)
	if _, err := exec.LookPath("pdftotext"); err != nil {
		fmt.Fprintln(os.Stderr, "pdftotext not found (poppler): the PDF was saved; extract its text another way")
		return nil
	}
	txt := strings.TrimSuffix(file, ".pdf") + ".txt"
	if err := exec.Command("pdftotext", "-layout", file, txt).Run(); err != nil {
		return fmt.Errorf("pdftotext: %w", err)
	}
	fmt.Fprintf(os.Stderr, "text: %s\n", txt)
	text, _ := os.ReadFile(txt)
	os.Stdout.Write(text)
	return nil
}

func datasets(args []string) error {
	fs := flag.NewFlagSet("datasets", flag.ContinueOnError)
	query := fs.String("query", "", "what the dataset is about")
	limit := fs.Int("limit", 10, "results")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *query == "" {
		*query = strings.Join(fs.Args(), " ")
	}
	u := "https://huggingface.co/api/datasets?" + url.Values{"search": {*query}, "limit": {fmt.Sprint(*limit)},
		"sort": {"downloads"}, "direction": {"-1"}}.Encode()
	resp, err := httpc.Get(u)
	if err != nil {
		return err
	}
	var hf []struct {
		ID        string   `json:"id"`
		Downloads int      `json:"downloads"`
		Likes     int      `json:"likes"`
		Tags      []string `json:"tags"`
	}
	json.NewDecoder(resp.Body).Decode(&hf)
	resp.Body.Close()
	fmt.Println("Hugging Face (load with: datasets.load_dataset(ID)):")
	if len(hf) == 0 {
		fmt.Println("  none found; try fewer or broader words")
	}
	for _, d := range hf {
		var tags []string
		for _, t := range d.Tags {
			if strings.HasPrefix(t, "task_categories:") || strings.HasPrefix(t, "size_categories:") {
				tags = append(tags, t[strings.Index(t, ":")+1:])
			}
		}
		fmt.Printf("  %s  (downloads %d, likes %d) %s\n", d.ID, d.Downloads, d.Likes, strings.Join(tags, ", "))
	}
	if key := os.Getenv("TAVILY_API_KEY"); key != "" {
		body, _ := json.Marshal(map[string]any{"api_key": key, "query": "machine learning dataset " + *query,
			"max_results": 8, "search_depth": "basic", "include_domains": []string{"kaggle.com", "huggingface.co"}})
		resp, err := httpc.Post("https://api.tavily.com/search", "application/json", strings.NewReader(string(body)))
		if err == nil {
			var r struct {
				Results []struct{ Title, URL string } `json:"results"`
			}
			json.NewDecoder(resp.Body).Decode(&r)
			resp.Body.Close()
			fmt.Println("\nWeb (Tavily; Kaggle: kaggle datasets download -d OWNER/NAME --unzip):")
			for _, x := range r.Results {
				fmt.Printf("  %s\n    %s\n", x.Title, x.URL)
			}
		}
	}
	return nil
}
