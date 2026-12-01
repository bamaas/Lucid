package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// YouTubeClient fetches video transcripts via the Supadata API.
type YouTubeClient struct {
	apiKey     string
	baseURL    string
	lang       string
	httpClient *http.Client
}

type transcriptResponse struct {
	Content string `json:"content"`
	Lang    string `json:"lang"`
}

type asyncResponse struct {
	JobID string `json:"jobId"`
}

type jobResult struct {
	Status  string `json:"status"`
	Content string `json:"content"`
	Lang    string `json:"lang"`
	Error   *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

const (
	pollInterval    = 1 * time.Second
	maxPollAttempts = 60
)

// NewYouTubeClient creates a Supadata transcript client.
func NewYouTubeClient(apiKey string) *YouTubeClient {
	return &YouTubeClient{
		apiKey:  apiKey,
		baseURL: "https://api.supadata.ai",
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				ResponseHeaderTimeout: 10 * time.Second,
				IdleConnTimeout:       90 * time.Second,
			},
		},
	}
}

// SetBaseURL overrides the Supadata API endpoint (used in tests).
func (yt *YouTubeClient) SetBaseURL(u string) { yt.baseURL = u }

// SetLang sets the preferred transcript language (ISO 639-1, e.g. "en").
// Without it Supadata returns whichever track comes first, which for videos
// with auto-translated tracks can be any language. Supadata falls back to an
// available language when the preferred one does not exist. Empty means no
// preference.
func (yt *YouTubeClient) SetLang(lang string) { yt.lang = lang }

// FetchTranscript retrieves the transcript for a YouTube video URL. It
// handles both synchronous (200) and asynchronous (202) responses. Every
// failure path, including an empty or whitespace-only transcript, returns a
// non-nil *Result with OK=false. Every such path wraps ErrScrapeFailed
// (docs/adr/032-scrape-failure-keeps-inbox-item.md) except a context
// cancellation while polling, which is reported via ctx.Err() instead —
// processInbox checks that before counting an attempt, so it need not also
// wrap ErrScrapeFailed. A short but non-empty transcript is left alone,
// since a short video legitimately has one.
func (yt *YouTubeClient) FetchTranscript(ctx context.Context, videoURL string) (*Result, error) {
	endpoint := fmt.Sprintf("%s/v1/transcript?url=%s&text=true", yt.baseURL, url.QueryEscape(videoURL))
	if yt.lang != "" {
		endpoint += "&lang=" + url.QueryEscape(yt.lang)
	}

	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return &Result{OK: false}, fmt.Errorf("%w: creating supadata request: %w", ErrScrapeFailed, err)
	}
	req.Header.Set("x-api-key", yt.apiKey)

	resp, err := yt.httpClient.Do(req)
	if err != nil {
		return &Result{OK: false}, fmt.Errorf("%w: supadata transcript request for %s: %w", ErrScrapeFailed, videoURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return &Result{OK: false}, fmt.Errorf("%w: reading supadata response: %w", ErrScrapeFailed, err)
	}

	switch resp.StatusCode {
	case http.StatusOK:
		var tr transcriptResponse
		if err := json.Unmarshal(body, &tr); err != nil {
			return &Result{OK: false}, fmt.Errorf("%w: parsing supadata response: %w", ErrScrapeFailed, err)
		}
		if strings.TrimSpace(tr.Content) == "" {
			return &Result{OK: false}, fmt.Errorf("%w: empty transcript for %s", ErrScrapeFailed, videoURL)
		}
		return &Result{Content: tr.Content, OK: true}, nil

	case http.StatusAccepted:
		var ar asyncResponse
		if err := json.Unmarshal(body, &ar); err != nil {
			return &Result{OK: false}, fmt.Errorf("%w: parsing supadata async response: %w", ErrScrapeFailed, err)
		}
		if ar.JobID == "" {
			return &Result{OK: false}, fmt.Errorf("%w: supadata returned 202 without jobId", ErrScrapeFailed)
		}
		return yt.pollJob(ctx, ar.JobID, videoURL)

	case 206:
		return &Result{OK: false}, fmt.Errorf("%w: supadata: transcript unavailable for %s", ErrScrapeFailed, videoURL)

	default:
		return &Result{OK: false}, fmt.Errorf("%w: supadata returned %d for %s: %s", ErrScrapeFailed, resp.StatusCode, videoURL, string(body))
	}
}

func (yt *YouTubeClient) pollJob(ctx context.Context, jobID, videoURL string) (*Result, error) {
	endpoint := fmt.Sprintf("%s/v1/transcript/%s", yt.baseURL, url.PathEscape(jobID))

	// Tolerate transient HTTP errors (5xx, 429) up to a limit before giving up.
	transientErrors := 0
	const maxTransientErrors = 3

	for range maxPollAttempts {
		select {
		case <-ctx.Done():
			return &Result{OK: false}, fmt.Errorf("context cancelled while polling job %s: %w", jobID, ctx.Err())
		case <-time.After(pollInterval):
		}

		req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
		if err != nil {
			return &Result{OK: false}, fmt.Errorf("%w: creating poll request: %w", ErrScrapeFailed, err)
		}
		req.Header.Set("x-api-key", yt.apiKey)

		resp, err := yt.httpClient.Do(req)
		if err != nil {
			return &Result{OK: false}, fmt.Errorf("%w: polling supadata job %s: %w", ErrScrapeFailed, jobID, err)
		}

		body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
		_ = resp.Body.Close()
		if err != nil {
			return &Result{OK: false}, fmt.Errorf("%w: reading poll response: %w", ErrScrapeFailed, err)
		}

		if resp.StatusCode != http.StatusOK {
			if resp.StatusCode == 429 || resp.StatusCode >= 500 {
				transientErrors++
				if transientErrors <= maxTransientErrors {
					continue
				}
			}
			return &Result{OK: false}, fmt.Errorf("%w: supadata poll returned %d for job %s: %s", ErrScrapeFailed, resp.StatusCode, jobID, string(body))
		}

		var jr jobResult
		if err := json.Unmarshal(body, &jr); err != nil {
			return &Result{OK: false}, fmt.Errorf("%w: parsing poll response: %w", ErrScrapeFailed, err)
		}

		switch jr.Status {
		case "completed":
			if strings.TrimSpace(jr.Content) == "" {
				return &Result{OK: false}, fmt.Errorf("%w: empty transcript for %s", ErrScrapeFailed, videoURL)
			}
			return &Result{Content: jr.Content, OK: true}, nil
		case "failed":
			msg := "unknown error"
			if jr.Error != nil {
				msg = jr.Error.Message
			}
			return &Result{OK: false}, fmt.Errorf("%w: supadata job %s failed: %s", ErrScrapeFailed, jobID, msg)
		case "queued", "active":
			// keep polling
		default:
			return &Result{OK: false}, fmt.Errorf("%w: supadata job %s unknown status: %s", ErrScrapeFailed, jobID, jr.Status)
		}
	}

	return &Result{OK: false}, fmt.Errorf("%w: supadata job %s timed out after %d attempts", ErrScrapeFailed, jobID, maxPollAttempts)
}

// IsYouTubeURL reports whether the given URL points to a YouTube video.
func IsYouTubeURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	host = strings.TrimPrefix(host, "www.")
	host = strings.TrimPrefix(host, "m.")

	switch host {
	case "youtube.com":
		return u.Path == "/watch" || strings.HasPrefix(u.Path, "/shorts/")
	case "youtu.be":
		return u.Path != "" && u.Path != "/"
	default:
		return false
	}
}
