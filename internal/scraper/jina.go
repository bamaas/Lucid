package scraper

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Scraper fetches page content for the inbox pipeline. For non-YouTube URLs
// it tries an ordered fallback chain (docs/adr/033-scraper-fallback-chain.md):
// GitHub README API, Jina Reader, direct GET + go-trafilatura, Wayback
// snapshot + go-trafilatura. See chain.go for the orchestration.
type Scraper struct {
	baseURL        string
	githubBaseURL  string
	waybackBaseURL string
	tavilyBaseURL  string
	httpClient     *http.Client
	directClient   *http.Client
	youtube        *YouTubeClient
	jinaAPIKey     string
	tavilyAPIKey   string
}

// maxResponseBytes limits the size of scrape responses to prevent OOM (10 MB).
const maxResponseBytes = 10 * 1024 * 1024

// Result is the outcome of a scrape. Source names which chain step produced
// Content: "github", "jina", "direct", "wayback", "tavily" or "supadata"
// (YouTube).
type Result struct {
	Content string
	OK      bool
	Source  string
}

func New() *Scraper {
	return &Scraper{
		baseURL:        "https://r.jina.ai/",
		githubBaseURL:  "https://api.github.com",
		waybackBaseURL: "https://web.archive.org",
		tavilyBaseURL:  "https://api.tavily.com",
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				ResponseHeaderTimeout: 10 * time.Second,
				IdleConnTimeout:       90 * time.Second,
			},
		},
		directClient: defaultDirectClient(),
	}
}

// SetBaseURL overrides the Jina Reader endpoint (used in tests).
func (s *Scraper) SetBaseURL(url string) { s.baseURL = url }

// SetGitHubBaseURL overrides the GitHub API endpoint (used in tests).
// Default: https://api.github.com.
func (s *Scraper) SetGitHubBaseURL(url string) { s.githubBaseURL = url }

// SetWaybackBaseURL overrides the Wayback Machine endpoint (used in tests).
// Default: https://web.archive.org.
func (s *Scraper) SetWaybackBaseURL(url string) { s.waybackBaseURL = url }

// SetDirectClient replaces the client used by the direct-fetch step (ADR-033).
// Tests pass a plain client or one with a stub RoundTripper; production code
// never needs this since New's default client already has the address guard.
func (s *Scraper) SetDirectClient(c *http.Client) { s.directClient = c }

// SetYouTubeClient attaches a Supadata YouTube client for transcript fetching.
func (s *Scraper) SetYouTubeClient(yt *YouTubeClient) { s.youtube = yt }

// SetJinaAPIKey sets the Jina Reader API key sent as "Authorization: Bearer
// <key>" on requests to r.jina.ai. Empty means keyless (~20 requests/minute).
func (s *Scraper) SetJinaAPIKey(key string) { s.jinaAPIKey = key }

// SetTavilyAPIKey sets the Tavily Extract API key (ADR-034). Empty means the
// tavily chain step is skipped (returns errSkip) and no request is ever made.
func (s *Scraper) SetTavilyAPIKey(key string) { s.tavilyAPIKey = key }

// SetTavilyBaseURL overrides the Tavily Extract API endpoint (used in
// tests). Default: https://api.tavily.com.
func (s *Scraper) SetTavilyBaseURL(u string) { s.tavilyBaseURL = u }

// fetchJina retrieves targetURL's markdown via Jina Reader. It returns
// ("", err) on any failure; it never evaluates content quality itself — that
// is the chain's job (chain.go), shared across every step via checkContent.
func (s *Scraper) fetchJina(ctx context.Context, targetURL string) (string, error) {
	jinaURL := s.baseURL + targetURL
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jinaURL, nil)
	if err != nil {
		return "", fmt.Errorf("creating jina request: %w", err)
	}
	req.Header.Set("Accept", "text/markdown")
	if s.jinaAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.jinaAPIKey)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", fmt.Errorf("reading jina response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	return string(body), nil
}
