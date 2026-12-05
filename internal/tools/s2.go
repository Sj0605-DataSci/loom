package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// s2 is a Semantic Scholar client: one request per second (the shared limit without a key), backoff on 429, and
// without the key when the key is refused.
type s2 struct {
	ctx  context.Context
	http *http.Client
	key  string
	base string
	gap  time.Duration
}

func newS2(env Env) *s2 {
	return &s2{ctx: env.Ctx, http: env.HTTP, key: env.Getenv("S2_API_KEY"), base: "https://api.semanticscholar.org/graph/v1",
		gap: 1100 * time.Millisecond}
}

func (c *s2) get(path string, q url.Values, out any) error {
	var last error
	for attempt := range 5 {
		time.Sleep(c.gap)
		req, err := http.NewRequestWithContext(c.ctx, http.MethodGet, c.base+path+"?"+q.Encode(), nil)
		if err != nil {
			return err
		}
		if c.key != "" {
			req.Header.Set("x-api-key", c.key)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			last = err
			continue
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		switch {
		case err != nil:
			last = err
		case resp.StatusCode == http.StatusTooManyRequests:
			last = errors.New("rate limited by Semantic Scholar (set S2_API_KEY for a private limit)")
			time.Sleep(time.Duration(5*(attempt+1)) * c.gap)
		case resp.StatusCode == http.StatusForbidden && c.key != "":
			c.key = ""
		case resp.StatusCode >= 300:
			return fmt.Errorf("semantic scholar: HTTP %d: %.300s", resp.StatusCode, body)
		default:
			return json.Unmarshal(body, out)
		}
	}
	return last
}

const paperFields = "title,authors,venue,year,abstract,citationCount,referenceCount,influentialCitationCount," +
	"openAccessPdf,fieldsOfStudy,publicationDate,tldr,externalIds"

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
	Fields   []string `json:"fieldsOfStudy"`
	TLDR     *struct {
		Text string `json:"text"`
	} `json:"tldr"`
	OpenPDF *struct {
		URL string `json:"url"`
	} `json:"openAccessPdf"`
	External map[string]any `json:"externalIds"`
}

func (p paper) arxiv() string {
	s, _ := p.External["ArXiv"].(string)
	return s
}

// pdfURL is where the paper's PDF can be fetched: arXiv first, as NoteWeave did, then the open-access copy.
func (p paper) pdfURL() string {
	if ax := p.arxiv(); ax != "" {
		return "https://arxiv.org/pdf/" + ax
	}
	if p.OpenPDF != nil {
		return p.OpenPDF.URL
	}
	return ""
}
