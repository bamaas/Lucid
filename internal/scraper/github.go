package scraper

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// githubReservedSegments are GitHub path segments that look like a repo
// owner but are not: GitHub's own site sections. A URL like
// github.com/orgs/x or github.com/marketplace/actions must fall straight
// through to Jina instead of being treated as owner=orgs, repo=x.
var githubReservedSegments = map[string]bool{
	"orgs":        true,
	"topics":      true,
	"features":    true,
	"marketplace": true,
	"settings":    true,
	"login":       true,
	"explore":     true,
	"sponsors":    true,
	"about":       true,
	"pricing":     true,
	"search":      true,
	"collections": true,
	"trending":    true,
	"enterprise":  true,
}

// githubRepoRoot reports whether targetURL is a GitHub repo-root URL —
// github.com or www.github.com, path exactly "/<owner>/<repo>" (optional
// trailing slash; query and fragment ignored) — and, if so, returns owner
// and repo with a trailing ".git" stripped from repo.
func githubRepoRoot(targetURL string) (owner, repo string, ok bool) {
	u, err := url.Parse(targetURL)
	if err != nil {
		return "", "", false
	}

	host := strings.ToLower(u.Hostname())
	if host != "github.com" && host != "www.github.com" {
		return "", "", false
	}

	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}

	owner, repo = parts[0], parts[1]
	if githubReservedSegments[strings.ToLower(owner)] {
		return "", "", false
	}

	repo = strings.TrimSuffix(repo, ".git")
	if repo == "" {
		return "", "", false
	}

	return owner, repo, true
}

// fetchGitHub retrieves a GitHub repo's README via the REST API. It returns
// ("", errSkip) when targetURL is not a repo-root URL, so the chain falls
// through to Jina without this step counting as a failure.
func (s *Scraper) fetchGitHub(ctx context.Context, targetURL string) (string, error) {
	owner, repo, ok := githubRepoRoot(targetURL)
	if !ok {
		return "", errSkip
	}

	readmeURL := fmt.Sprintf("%s/repos/%s/%s/readme", s.githubBaseURL, url.PathEscape(owner), url.PathEscape(repo))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, readmeURL, nil)
	if err != nil {
		return "", fmt.Errorf("creating github request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github.raw")
	req.Header.Set("User-Agent", "LucidVault") // GitHub rejects requests without one

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", fmt.Errorf("reading github response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	return fmt.Sprintf("# %s/%s\n\n%s", owner, repo, string(body)), nil
}
