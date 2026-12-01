package scraper

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

type Scraper struct {
	baseURL    string
	httpClient *http.Client
	youtube    *YouTubeClient
	jinaAPIKey string
}

// maxResponseBytes limits the size of scrape responses to prevent OOM (10 MB).
const maxResponseBytes = 10 * 1024 * 1024

type Result struct {
	Content string
	OK      bool
}

func New() *Scraper {
	return &Scraper{
		baseURL: "https://r.jina.ai/",
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				ResponseHeaderTimeout: 10 * time.Second,
				IdleConnTimeout:       90 * time.Second,
			},
		},
	}
}

// SetBaseURL overrides the Jina Reader endpoint (used in tests).
func (s *Scraper) SetBaseURL(url string) { s.baseURL = url }

// SetYouTubeClient attaches a Supadata YouTube client for transcript fetching.
func (s *Scraper) SetYouTubeClient(yt *YouTubeClient) { s.youtube = yt }

// SetJinaAPIKey sets the Jina Reader API key sent as "Authorization: Bearer
// <key>" on requests to r.jina.ai. Empty means keyless (~20 requests/minute).
func (s *Scraper) SetJinaAPIKey(key string) { s.jinaAPIKey = key }

// Scrape fetches content for a URL. YouTube URLs are routed to Supadata for
// transcript extraction when a YouTubeClient is configured. On any failure —
// transport error, non-200 status, or a 200 whose body isn't real page
// content — it returns a non-nil *Result with OK=false and an error wrapping
// ErrScrapeFailed (docs/adr/032-scrape-failure-keeps-inbox-item.md). It never
// falls back to a stub.
func (s *Scraper) Scrape(ctx context.Context, targetURL string) (*Result, error) {
	if s.youtube != nil && IsYouTubeURL(targetURL) {
		return s.youtube.FetchTranscript(ctx, targetURL)
	}

	u, err := url.Parse(targetURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return &Result{OK: false}, fmt.Errorf("%w: invalid URL scheme for %s", ErrScrapeFailed, targetURL)
	}

	jinaURL := s.baseURL + targetURL
	req, err := http.NewRequestWithContext(ctx, "GET", jinaURL, nil)
	if err != nil {
		return &Result{OK: false}, fmt.Errorf("%w: creating jina request: %w", ErrScrapeFailed, err)
	}
	req.Header.Set("Accept", "text/markdown")
	if s.jinaAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.jinaAPIKey)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return &Result{OK: false}, fmt.Errorf("%w: jina scrape of %s: %w", ErrScrapeFailed, targetURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return &Result{OK: false}, fmt.Errorf("%w: reading jina response: %w", ErrScrapeFailed, err)
	}

	if resp.StatusCode != http.StatusOK {
		return &Result{OK: false}, fmt.Errorf("%w: jina returned %d for %s", ErrScrapeFailed, resp.StatusCode, targetURL)
	}

	content := string(body)
	if checkErr := checkContent(content); checkErr != nil {
		return &Result{OK: false}, fmt.Errorf("%w: %w for %s", ErrScrapeFailed, checkErr, targetURL)
	}

	return &Result{Content: content, OK: true}, nil
}
