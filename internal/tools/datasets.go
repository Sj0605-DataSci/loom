package tools

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func runDatasets(env Env, args []string) error {
	fs := flag.NewFlagSet("datasets", flag.ContinueOnError)
	q := fs.String("query", "", "what the dataset is about")
	limit := fs.Int("limit", 10, "results")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	text, err := query(*q, rest)
	if err != nil {
		return err
	}
	if err := huggingFace(env, text, *limit); err != nil {
		return err
	}
	if key := env.Getenv("TAVILY_API_KEY"); key != "" {
		return tavily(env, key, text)
	}
	return nil
}

func huggingFace(env Env, q string, limit int) error {
	u := "https://huggingface.co/api/datasets?" + url.Values{"search": {q}, "limit": {strconv.Itoa(limit)},
		"sort": {"downloads"}, "direction": {"-1"}}.Encode()
	var ds []struct {
		ID        string   `json:"id"`
		Downloads int      `json:"downloads"`
		Likes     int      `json:"likes"`
		Tags      []string `json:"tags"`
	}
	if err := getJSON(env, u, &ds); err != nil {
		return fmt.Errorf("hugging face: %w", err)
	}
	fmt.Fprintln(env.Stdout, "Hugging Face (load with: datasets.load_dataset(ID)):")
	if len(ds) == 0 {
		fmt.Fprintln(env.Stdout, "  none found; try fewer or broader words")
	}
	for _, d := range ds {
		var tags []string
		for _, t := range d.Tags {
			if k, v, ok := strings.Cut(t, ":"); ok && (k == "task_categories" || k == "size_categories") {
				tags = append(tags, v)
			}
		}
		fmt.Fprintf(env.Stdout, "  %s  (downloads %d, likes %d) %s\n", d.ID, d.Downloads, d.Likes,
			strings.Join(tags, ", "))
	}
	return nil
}

// tavily adds Kaggle and web results, as NoteWeave's dataset picker did.
func tavily(env Env, key, q string) error {
	body, err := json.Marshal(map[string]any{"api_key": key, "query": "machine learning dataset " + q,
		"max_results": 8, "search_depth": "basic", "include_domains": []string{"kaggle.com", "huggingface.co"}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(env.Ctx, http.MethodPost, "https://api.tavily.com/search",
		bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := env.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("tavily: %w", err)
	}
	defer resp.Body.Close()
	var r struct {
		Results []struct{ Title, URL string } `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return fmt.Errorf("tavily: %w", err)
	}
	fmt.Fprintln(env.Stdout, "\nWeb (Tavily; Kaggle: kaggle datasets download -d OWNER/NAME --unzip):")
	for _, x := range r.Results {
		fmt.Fprintf(env.Stdout, "  %s\n    %s\n", x.Title, x.URL)
	}
	return nil
}

func getJSON(env Env, u string, out any) error {
	resp, err := env.get(u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
