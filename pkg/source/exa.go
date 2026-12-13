package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// SearchHit is one result from a SearchProvider.
type SearchHit struct {
	Title         string  `json:"title"`
	URL           string  `json:"url"`
	Snippet       string  `json:"snippet,omitempty"`
	PublishedDate string  `json:"published_date,omitempty"`
	Score         float64 `json:"score,omitempty"`
}

// SearchProvider abstracts native search backends (Exa, etc.).
type SearchProvider interface {
	Search(ctx context.Context, query string, maxResults int) ([]SearchHit, error)
}

const defaultExaBaseURL = "https://api.exa.ai"

// ExaProvider is a native Exa HTTP search provider.
type ExaProvider struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

type exaRequest struct {
	Query      string          `json:"query"`
	NumResults int             `json:"numResults"`
	Contents   map[string]bool `json:"contents"`
}

type exaResponse struct {
	Results []struct {
		Title         string   `json:"title"`
		URL           string   `json:"url"`
		Text          string   `json:"text"`
		Summary       string   `json:"summary"`
		Snippet       string   `json:"snippet"`
		Highlights    []string `json:"highlights"`
		PublishedDate string   `json:"publishedDate"`
		PublishedAlt  string   `json:"published_date"`
		Score         float64  `json:"score"`
	} `json:"results"`
}

func (p *ExaProvider) Search(ctx context.Context, query string, maxResults int) ([]SearchHit, error) {
	if p == nil {
		return nil, fmt.Errorf("exa: nil provider")
	}
	if maxResults <= 0 {
		maxResults = 10
	}
	base := strings.TrimSuffix(p.BaseURL, "/")
	if base == "" {
		base = defaultExaBaseURL
	}
	body, _ := json.Marshal(exaRequest{Query: query, NumResults: maxResults, Contents: map[string]bool{"text": true}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/search", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if p.APIKey != "" {
		req.Header.Set("x-api-key", p.APIKey)
	}
	client := p.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBytes+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("exa search http %d: %s", resp.StatusCode, truncateRunes(string(data), 500))
	}
	var parsed exaResponse
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("exa search decode: %w", err)
	}
	hits := make([]SearchHit, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		snip := r.Snippet
		if snip == "" {
			snip = r.Text
		}
		if snip == "" {
			snip = r.Summary
		}
		if snip == "" && len(r.Highlights) > 0 {
			snip = strings.Join(r.Highlights, " ")
		}
		date := r.PublishedDate
		if date == "" {
			date = r.PublishedAlt
		}
		hits = append(hits, SearchHit{Title: r.Title, URL: r.URL, Snippet: snip, PublishedDate: date, Score: r.Score})
	}
	return hits, nil
}

func (r *Router) searchProvider() SearchProvider {
	if r.Config.SearchProvider != nil {
		return r.Config.SearchProvider
	}
	if r.Config.ExaAPIKey != "" {
		return &ExaProvider{APIKey: r.Config.ExaAPIKey, BaseURL: r.Config.ExaBaseURL, HTTPClient: r.Config.HTTPClient}
	}
	return nil
}
