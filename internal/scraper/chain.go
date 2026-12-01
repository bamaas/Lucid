package scraper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
)

// step is one link in the scrape fallback chain (docs/adr/033-scraper-
// fallback-chain.md). fetch returns the page's raw text content, or
// ("", errSkip) when the step does not apply to this URL at all.
type step struct {
	name  string
	fetch func(ctx context.Context, targetURL string) (string, error)
}

// steps returns the fallback chain in order: GitHub README (repo roots
// only) → Jina Reader → direct fetch → Wayback snapshot → Tavily Extract
// (optional, only when a TAVILY_API_KEY is configured; ADR-034).
func (s *Scraper) steps() []step {
	return []step{
		{name: "github", fetch: s.fetchGitHub},
		{name: "jina", fetch: s.fetchJina},
		{name: "direct", fetch: s.fetchDirect},
		{name: "wayback", fetch: s.fetchWayback},
		{name: "tavily", fetch: s.fetchTavily},
	}
}

// Scrape fetches content for a URL. YouTube URLs are routed to Supadata for
// transcript extraction when a YouTubeClient is configured (Source =
// "supadata"). Otherwise it runs the fallback chain in order and returns the
// first step whose content passes ADR-032's content check (Source names the
// step). On any failure — transport error, non-200 status, a 200 whose body
// isn't real content, or every step failing — it returns a non-nil *Result
// with OK=false and an error wrapping ErrScrapeFailed, except when ctx is
// canceled or times out, where it returns bare ctx.Err() instead so the
// caller (cmd/main.go) can tell shutdown apart from a real scrape failure
// and not count it as an attempt. It never falls back to a stub, and it
// never retries; the caller owns that.
func (s *Scraper) Scrape(ctx context.Context, targetURL string) (*Result, error) {
	if s.youtube != nil && IsYouTubeURL(targetURL) {
		result, err := s.youtube.FetchTranscript(ctx, targetURL)
		if err == nil && result != nil {
			result.Source = "supadata"
		}
		return result, err
	}

	u, err := url.Parse(targetURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return &Result{OK: false}, fmt.Errorf("%w: invalid URL scheme for %s", ErrScrapeFailed, targetURL)
	}

	var reasons []string
	for _, st := range s.steps() {
		if ctx.Err() != nil {
			return &Result{OK: false}, ctx.Err()
		}

		content, fetchErr := st.fetch(ctx, targetURL)
		if fetchErr != nil {
			if errors.Is(fetchErr, errSkip) {
				continue
			}
			if ctx.Err() != nil {
				return &Result{OK: false}, ctx.Err()
			}
			slog.Debug("scrape step failed", "url", targetURL, "step", st.name, "reason", fetchErr.Error())
			reasons = append(reasons, fmt.Sprintf("%s: %s", st.name, fetchErr.Error()))
			continue
		}

		if checkErr := checkContent(content); checkErr != nil {
			slog.Debug("scrape step failed", "url", targetURL, "step", st.name, "reason", checkErr.Error())
			reasons = append(reasons, fmt.Sprintf("%s: %s", st.name, checkErr.Error()))
			continue
		}

		slog.Info("scraped", "url", targetURL, "source", st.name)
		return &Result{Content: content, OK: true, Source: st.name}, nil
	}

	return &Result{OK: false}, fmt.Errorf("%w for %s: %s", ErrScrapeFailed, targetURL, strings.Join(reasons, "; "))
}
