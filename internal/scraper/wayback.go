package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// waybackTimestampRe matches the 14-digit Wayback Machine snapshot
// timestamp (YYYYMMDDhhmmss).
var waybackTimestampRe = regexp.MustCompile(`^\d{14}$`)

// errNoSnapshot is returned by every CDX-lookup failure mode (non-200,
// invalid JSON, too few rows, a malformed timestamp) so they all collapse to
// the single "no snapshot" reason the plan specifies.
var errNoSnapshot = errors.New("no snapshot")

// fetchWayback looks up the latest 200-status snapshot of targetURL via the
// CDX API, fetches it, and extracts its main content with go-trafilatura
// (ADR-033 section 5). Unlike the direct step, this uses the Scraper's
// ordinary (unguarded) client: the host is always waybackBaseURL, not an
// address taken from the inbox item.
func (s *Scraper) fetchWayback(ctx context.Context, targetURL string) (string, error) {
	ts, err := s.waybackSnapshotTimestamp(ctx, targetURL)
	if err != nil {
		return "", err
	}

	snapshotURL := fmt.Sprintf("%s/web/%sid_/%s", s.waybackBaseURL, ts, targetURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, snapshotURL, nil)
	if err != nil {
		return "", fmt.Errorf("creating wayback snapshot request: %w", err)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", fmt.Errorf("reading wayback snapshot: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("snapshot HTTP %d", resp.StatusCode)
	}

	contentType := resp.Header.Get("Content-Type")
	if !strings.Contains(strings.ToLower(contentType), "html") {
		return "", fmt.Errorf("not HTML (%s)", contentType)
	}

	pageURL, _ := url.Parse(targetURL)
	return extractArticle(body, pageURL)
}

// waybackSnapshotTimestamp queries the CDX API for the latest 200-status
// snapshot of targetURL and returns its 14-digit timestamp. Every failure
// mode reports errNoSnapshot.
func (s *Scraper) waybackSnapshotTimestamp(ctx context.Context, targetURL string) (string, error) {
	cdxURL := fmt.Sprintf("%s/cdx/search/cdx?output=json&limit=-1&filter=statuscode:200&fl=timestamp&url=%s",
		s.waybackBaseURL, url.QueryEscape(targetURL))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cdxURL, nil)
	if err != nil {
		return "", fmt.Errorf("creating wayback cdx request: %w", err)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", errNoSnapshot
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", errNoSnapshot
	}
	if resp.StatusCode != http.StatusOK {
		return "", errNoSnapshot
	}

	var rows [][]string
	if err := json.Unmarshal(body, &rows); err != nil {
		return "", errNoSnapshot
	}
	if len(rows) < 2 {
		return "", errNoSnapshot
	}

	last := rows[len(rows)-1]
	if len(last) < 1 || !waybackTimestampRe.MatchString(last[0]) {
		return "", errNoSnapshot
	}

	return last[0], nil
}
