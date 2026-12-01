package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// Tests for the Scrape Chain (ADR-033): GitHub README → Jina → direct fetch +
// go-trafilatura → Wayback snapshot + go-trafilatura. Every backend is a local
// stub; nothing here touches the real network.

const (
	chainTarget       = "https://example.com/article"
	waybackTimestamp  = "20250101123456"
	articleSentence   = "The starter doubled in size within six hours on the warm kitchen shelf."
	directAccept      = "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8"
	directAcceptLang  = "en-US,en;q=0.9"
	githubRawAccept   = "application/vnd.github.raw"
	githubUserAgent   = "LucidVault"
	directOfflineMsg  = "direct fetch disabled in test"
	cdxSnapshotJSON   = `[["timestamp"],["` + waybackTimestamp + `"]]`
	cdxNoSnapshotJSON = `[]`
)

// articleHTML is a plain, server-rendered article page with well over 600
// chars of prose, which go-trafilatura should extract.
var articleHTML = `<!DOCTYPE html>
<html><head><title>Field Notes on Sourdough</title></head>
<body>
<nav><a href="/">Home</a> <a href="/about">About</a></nav>
<article>
<h1>Field Notes on Sourdough</h1>
<p>` + articleSentence + ` That was the first sign that the culture had finally settled after two weeks of daily feeding with equal parts flour and water.</p>
<p>Hydration matters more than most beginner guides admit. A wetter dough ferments faster, spreads wider on the stone, and produces a more open crumb, while a stiffer dough is easier to shape and holds its height in the oven.</p>
<p>Timing the bulk fermentation by the clock rarely works. Watching the dough instead, looking for a domed surface, a few bubbles along the sides of the container, and roughly a fifty percent rise, gives far more consistent loaves from week to week.</p>
<p>Shaping is where most of the tension is built. A few firm folds followed by a short rest on the bench, then a final tight roll, keep the loaf from collapsing when it is turned out of the basket after a cold night in the fridge.</p>
<p>Baking in a preheated cast iron pot traps the steam during the first twenty minutes, which keeps the crust soft long enough for the loaf to expand fully before the lid comes off and the crust can darken and crisp.</p>
</article>
<footer>Copyright notice</footer>
</body></html>`

// roundTripFunc adapts a function to http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// offlineDirectClient returns a client for SetDirectClient whose every
// request fails without touching the network.
func offlineDirectClient() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New(directOfflineMsg)
	})}
}

// withOfflineFallbacks makes every chain step other than Jina fail locally:
// GitHub and Wayback point at a 404 stub, the direct fetch at a failing
// client. Tests that only care about the Jina step use it so the chain
// cannot reach the real network.
func withOfflineFallbacks(t *testing.T, sc *Scraper) {
	t.Helper()
	notFound := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(notFound.Close)
	sc.SetGitHubBaseURL(notFound.URL)
	sc.SetWaybackBaseURL(notFound.URL)
	sc.SetDirectClient(offlineDirectClient())
}

// newCountingServer starts a stub that counts the requests it serves.
func newCountingServer(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func statusHandler(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
}

func bodyHandler(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
	}
}

// newDirectStub returns a client for SetDirectClient that answers every
// request with the given status, Content-Type and body, checks the direct
// fetch's request headers, and counts its calls.
func newDirectStub(t *testing.T, status int, contentType, body string) (*http.Client, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "Mozilla/5.0") {
			t.Errorf("direct User-Agent = %q, want a browser UA starting with Mozilla/5.0", ua)
		}
		if got := r.Header.Get("Accept"); got != directAccept {
			t.Errorf("direct Accept = %q, want %q", got, directAccept)
		}
		if got := r.Header.Get("Accept-Language"); got != directAcceptLang {
			t.Errorf("direct Accept-Language = %q, want %q", got, directAcceptLang)
		}
		h := http.Header{}
		if contentType != "" {
			h.Set("Content-Type", contentType)
		}
		return &http.Response{
			StatusCode: status,
			Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
			Header:     h,
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	})}
	return client, &calls
}

// countingDirectClient returns a direct client that fails every request and
// counts how often it was asked.
func countingDirectClient() (*http.Client, *atomic.Int32) {
	var calls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New(directOfflineMsg)
	})}
	return client, &calls
}

// waybackHandler serves the CDX query with cdxBody and the snapshot of target
// at /web/<ts>id_/<target> with snapshotBody, asserting the CDX query shape.
func waybackHandler(t *testing.T, target, cdxBody, snapshotBody string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cdx/search/cdx":
			q := r.URL.Query()
			want := map[string]string{
				"output": "json",
				"limit":  "-1",
				"filter": "statuscode:200",
				"fl":     "timestamp",
				"url":    target,
			}
			for k, v := range want {
				if got := q.Get(k); got != v {
					t.Errorf("CDX query %s = %q, want %q (raw query %q)", k, got, v, r.URL.RawQuery)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, cdxBody)
		case "/web/" + waybackTimestamp + "id_/" + target:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, snapshotBody)
		default:
			t.Errorf("unexpected Wayback request path %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func TestChain_JinaSuccessStopsChain(t *testing.T) {
	jina, jinaCalls := newCountingServer(t, bodyHandler(realisticArticle))
	github, githubCalls := newCountingServer(t, statusHandler(http.StatusNotFound))
	wayback, waybackCalls := newCountingServer(t, statusHandler(http.StatusNotFound))
	direct, directCalls := countingDirectClient()

	sc := New()
	sc.SetBaseURL(jina.URL + "/")
	sc.SetGitHubBaseURL(github.URL)
	sc.SetWaybackBaseURL(wayback.URL)
	sc.SetDirectClient(direct)

	result, err := sc.Scrape(context.Background(), chainTarget)
	if err != nil {
		t.Fatalf("Scrape: %v", err)
	}
	if !result.OK {
		t.Fatalf("OK = false, want true: %+v", result)
	}
	if result.Source != "jina" {
		t.Errorf("Source = %q, want %q", result.Source, "jina")
	}
	if result.Content != realisticArticle {
		t.Errorf("Content = %q, want the Jina body unchanged", result.Content)
	}
	if n := jinaCalls.Load(); n != 1 {
		t.Errorf("Jina calls = %d, want 1", n)
	}
	if n := githubCalls.Load(); n != 0 {
		t.Errorf("GitHub calls = %d, want 0 for a non-GitHub URL", n)
	}
	if n := directCalls.Load(); n != 0 {
		t.Errorf("direct calls = %d, want 0 after Jina succeeded", n)
	}
	if n := waybackCalls.Load(); n != 0 {
		t.Errorf("Wayback calls = %d, want 0 after Jina succeeded", n)
	}
}

func TestChain_GitHubRepoUsesReadme(t *testing.T) {
	readme := paddedArticle(400, "Bubbletea is a framework for building terminal apps.")

	tests := []struct {
		name   string
		target string
	}{
		{"repo root", "https://github.com/owner/repo"},
		{"trailing slash", "https://github.com/owner/repo/"},
		{"www host", "https://www.github.com/owner/repo"},
		{"mixed-case host", "https://GitHub.com/owner/repo"},
		{".git suffix stripped", "https://github.com/owner/repo.git"},
		{"query and fragment ignored", "https://github.com/owner/repo?tab=readme-ov-file#install"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			github, githubCalls := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("GitHub method = %s, want GET", r.Method)
				}
				if r.URL.Path != "/repos/owner/repo/readme" {
					t.Errorf("GitHub path = %q, want %q", r.URL.Path, "/repos/owner/repo/readme")
				}
				if got := r.Header.Get("Accept"); got != githubRawAccept {
					t.Errorf("GitHub Accept = %q, want %q", got, githubRawAccept)
				}
				if got := r.Header.Get("User-Agent"); got != githubUserAgent {
					t.Errorf("GitHub User-Agent = %q, want %q", got, githubUserAgent)
				}
				if _, ok := r.Header["Authorization"]; ok {
					t.Errorf("GitHub request sent an Authorization header, want none")
				}
				_, _ = io.WriteString(w, readme)
			})
			jina, jinaCalls := newCountingServer(t, bodyHandler(realisticArticle))

			sc := New()
			sc.SetBaseURL(jina.URL + "/")
			withOfflineFallbacks(t, sc)
			sc.SetGitHubBaseURL(github.URL)

			result, err := sc.Scrape(context.Background(), tt.target)
			if err != nil {
				t.Fatalf("Scrape: %v", err)
			}
			if !result.OK {
				t.Fatalf("OK = false, want true: %+v", result)
			}
			if result.Source != "github" {
				t.Errorf("Source = %q, want %q", result.Source, "github")
			}
			if !strings.HasPrefix(result.Content, "# owner/repo\n\n") {
				t.Errorf("Content does not start with the exact heading %q (could also match \"# owner/repo.git\" with a loose Contains check):\n%s", "# owner/repo\n\n", result.Content)
			}
			if !strings.Contains(result.Content, readme) {
				t.Errorf("Content does not contain the README body:\n%s", result.Content)
			}
			if n := githubCalls.Load(); n != 1 {
				t.Errorf("GitHub calls = %d, want 1", n)
			}
			if n := jinaCalls.Load(); n != 0 {
				t.Errorf("Jina calls = %d, want 0 after the GitHub README succeeded", n)
			}
		})
	}
}

func TestChain_GitHubNonRepoURLSkipsGitHub(t *testing.T) {
	tests := []string{
		"https://github.com/owner/repo/issues/1",
		"https://github.com/owner/repo/blob/main/README.md",
		"https://github.com/orgs/x",
		"https://github.com/Orgs/x", // uppercase reserved owner; owner check lowercases first
		"https://github.com/topics/go",
		"https://github.com/marketplace/actions",
		"https://github.com/owner",
		"https://github.com/",
		"https://github.com/owner/.git",  // repo becomes "" after stripping the .git suffix
		"https://github.com/owner//repo", // double slash: path splits into 3 segments, not 2
		"https://gist.github.com/owner/abc123",
		"https://example.com/owner/repo",
	}

	for _, target := range tests {
		t.Run(target, func(t *testing.T) {
			github, githubCalls := newCountingServer(t, bodyHandler(paddedArticle(400, "README")))
			jina, jinaCalls := newCountingServer(t, bodyHandler(realisticArticle))

			sc := New()
			sc.SetBaseURL(jina.URL + "/")
			withOfflineFallbacks(t, sc)
			sc.SetGitHubBaseURL(github.URL)

			result, err := sc.Scrape(context.Background(), target)
			if err != nil {
				t.Fatalf("Scrape: %v", err)
			}
			if result.Source != "jina" {
				t.Errorf("Source = %q, want %q", result.Source, "jina")
			}
			if n := githubCalls.Load(); n != 0 {
				t.Errorf("GitHub calls = %d, want 0 for a non-repo-root URL", n)
			}
			if n := jinaCalls.Load(); n != 1 {
				t.Errorf("Jina calls = %d, want 1", n)
			}
		})
	}
}

// TestChain_GitHubReservedWordAsRepoStillCountsAsRepo proves that a reserved
// word like "settings" is only checked in the owner position (github.go's
// githubReservedSegments), not the repo position — a user can genuinely own
// a repo literally named "settings", and github.com/owner/settings must
// still be treated as a repo root.
func TestChain_GitHubReservedWordAsRepoStillCountsAsRepo(t *testing.T) {
	readme := paddedArticle(400, "This repo happens to be named settings.")

	github, githubCalls := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/owner/settings/readme" {
			t.Errorf("GitHub path = %q, want %q", r.URL.Path, "/repos/owner/settings/readme")
		}
		_, _ = io.WriteString(w, readme)
	})
	jina, jinaCalls := newCountingServer(t, bodyHandler(realisticArticle))

	sc := New()
	sc.SetBaseURL(jina.URL + "/")
	withOfflineFallbacks(t, sc)
	sc.SetGitHubBaseURL(github.URL)

	result, err := sc.Scrape(context.Background(), "https://github.com/owner/settings")
	if err != nil {
		t.Fatalf("Scrape: %v", err)
	}
	if !result.OK {
		t.Fatalf("OK = false, want true: %+v", result)
	}
	if result.Source != "github" {
		t.Errorf("Source = %q, want %q", result.Source, "github")
	}
	if !strings.HasPrefix(result.Content, "# owner/settings\n\n") {
		t.Errorf("Content does not start with the exact heading %q:\n%s", "# owner/settings\n\n", result.Content)
	}
	if n := githubCalls.Load(); n != 1 {
		t.Errorf("GitHub calls = %d, want 1", n)
	}
	if n := jinaCalls.Load(); n != 0 {
		t.Errorf("Jina calls = %d, want 0 after the GitHub README succeeded", n)
	}
}

func TestChain_GitHubFailureFallsToJina(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"404 no README", statusHandler(http.StatusNotFound)},
		{"403 rate limited", statusHandler(http.StatusForbidden)},
		{"429 rate limited", statusHandler(http.StatusTooManyRequests)},
		{"tiny README fails the content check", bodyHandler("# repo\n\nTODO")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			github, githubCalls := newCountingServer(t, tt.handler)
			jina, jinaCalls := newCountingServer(t, bodyHandler(realisticArticle))

			sc := New()
			sc.SetBaseURL(jina.URL + "/")
			withOfflineFallbacks(t, sc)
			sc.SetGitHubBaseURL(github.URL)

			result, err := sc.Scrape(context.Background(), "https://github.com/owner/repo")
			if err != nil {
				t.Fatalf("Scrape: %v", err)
			}
			if result.Source != "jina" {
				t.Errorf("Source = %q, want %q", result.Source, "jina")
			}
			if result.Content != realisticArticle {
				t.Errorf("Content = %q, want the Jina body", result.Content)
			}
			if n := githubCalls.Load(); n != 1 {
				t.Errorf("GitHub calls = %d, want 1", n)
			}
			if n := jinaCalls.Load(); n != 1 {
				t.Errorf("Jina calls = %d, want 1", n)
			}
		})
	}
}

func TestChain_JinaJunkFallsToDirect(t *testing.T) {
	var polyfill strings.Builder
	for i := 0; i < 40; i++ {
		polyfill.WriteString("var p = function(o) { return o; };\n")
	}

	tests := []struct {
		name     string
		jinaBody string
	}{
		{"reddit block page", "You've been blocked by network security.\n\nTo continue, log in to your Reddit account or use your developer token"},
		{"javascript polyfill instead of the page", polyfill.String()},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			jina, _ := newCountingServer(t, bodyHandler(tt.jinaBody))
			wayback, waybackCalls := newCountingServer(t, statusHandler(http.StatusNotFound))
			direct, directCalls := newDirectStub(t, http.StatusOK, "text/html; charset=utf-8", articleHTML)

			sc := New()
			sc.SetBaseURL(jina.URL + "/")
			withOfflineFallbacks(t, sc)
			sc.SetWaybackBaseURL(wayback.URL)
			sc.SetDirectClient(direct)

			result, err := sc.Scrape(context.Background(), chainTarget)
			if err != nil {
				t.Fatalf("Scrape: %v", err)
			}
			if !result.OK {
				t.Fatalf("OK = false, want true: %+v", result)
			}
			if result.Source != "direct" {
				t.Errorf("Source = %q, want %q", result.Source, "direct")
			}
			if !strings.HasPrefix(result.Content, "# Field Notes on Sourdough\n\n") {
				t.Errorf("Content does not start with the extracted title heading %q:\n%s", "# Field Notes on Sourdough\n\n", result.Content)
			}
			if !strings.Contains(result.Content, articleSentence) {
				t.Errorf("Content does not contain the article sentence %q:\n%s", articleSentence, result.Content)
			}
			if strings.Contains(result.Content, "<p>") {
				t.Errorf("Content still contains HTML markup, want extracted text:\n%s", result.Content)
			}
			if n := directCalls.Load(); n != 1 {
				t.Errorf("direct calls = %d, want 1", n)
			}
			if n := waybackCalls.Load(); n != 0 {
				t.Errorf("Wayback calls = %d, want 0 after the direct fetch succeeded", n)
			}
		})
	}
}

// TestChain_DirectEmptyExtractionFallsToWayback covers the plan's own
// example (docs/plans/plan-scraper-fallback-chain.md "Edge cases"): a 200
// HTML response that go-trafilatura extracts no real text from (a bot-check
// shell page with no title and no prose, just a script-loaded root div) is
// not "no error", it's the direct step's own failure reason, and the chain
// must still fall through to Wayback.
func TestChain_DirectEmptyExtractionFallsToWayback(t *testing.T) {
	const emptyShellHTML = `<!DOCTYPE html>
<html><head></head><body><div id="root"></div><script src="/bundle.js"></script></body></html>`

	jina, _ := newCountingServer(t, bodyHandler("You've been blocked by network security.\n\nTo continue, log in to your Reddit account or use your developer token"))
	wayback, waybackCalls := newCountingServer(t, waybackHandler(t, chainTarget, cdxSnapshotJSON, articleHTML))
	direct, directCalls := newDirectStub(t, http.StatusOK, "text/html; charset=utf-8", emptyShellHTML)

	sc := New()
	sc.SetBaseURL(jina.URL + "/")
	withOfflineFallbacks(t, sc)
	sc.SetWaybackBaseURL(wayback.URL)
	sc.SetDirectClient(direct)

	result, err := sc.Scrape(context.Background(), chainTarget)
	if err != nil {
		t.Fatalf("Scrape: %v", err)
	}
	if !result.OK {
		t.Fatalf("OK = false, want true: %+v", result)
	}
	if result.Source != "wayback" {
		t.Errorf("Source = %q, want %q", result.Source, "wayback")
	}
	if strings.Contains(result.Content, "direct:") {
		t.Errorf("Content leaks the failed direct step's reason into a success result:\n%s", result.Content)
	}
	if n := directCalls.Load(); n != 1 {
		t.Errorf("direct calls = %d, want 1", n)
	}
	if n := waybackCalls.Load(); n != 2 {
		t.Errorf("Wayback calls = %d, want 2 (CDX query + snapshot)", n)
	}
}

func TestChain_DirectFailureFallsToWayback(t *testing.T) {
	jina, _ := newCountingServer(t, statusHandler(http.StatusInternalServerError))
	wayback, waybackCalls := newCountingServer(t, waybackHandler(t, chainTarget, cdxSnapshotJSON, articleHTML))
	direct, directCalls := newDirectStub(t, http.StatusForbidden, "text/html", "<html><body>Forbidden</body></html>")

	sc := New()
	sc.SetBaseURL(jina.URL + "/")
	withOfflineFallbacks(t, sc)
	sc.SetWaybackBaseURL(wayback.URL)
	sc.SetDirectClient(direct)

	result, err := sc.Scrape(context.Background(), chainTarget)
	if err != nil {
		t.Fatalf("Scrape: %v", err)
	}
	if !result.OK {
		t.Fatalf("OK = false, want true: %+v", result)
	}
	if result.Source != "wayback" {
		t.Errorf("Source = %q, want %q", result.Source, "wayback")
	}
	if !strings.HasPrefix(result.Content, "# Field Notes on Sourdough\n\n") {
		t.Errorf("Content does not start with the extracted title heading %q:\n%s", "# Field Notes on Sourdough\n\n", result.Content)
	}
	if !strings.Contains(result.Content, articleSentence) {
		t.Errorf("Content does not contain the article sentence %q:\n%s", articleSentence, result.Content)
	}
	if n := directCalls.Load(); n != 1 {
		t.Errorf("direct calls = %d, want 1", n)
	}
	if n := waybackCalls.Load(); n != 2 {
		t.Errorf("Wayback calls = %d, want 2 (CDX query + snapshot)", n)
	}
}

func TestChain_AllFailListsEveryStep(t *testing.T) {
	tests := []struct {
		name          string
		target        string
		github        http.HandlerFunc
		wayback       http.HandlerFunc
		wantReasons   []string
		unwantReasons []string
	}{
		{
			name:          "empty CDX result",
			target:        chainTarget,
			wayback:       bodyHandler(cdxNoSnapshotJSON),
			wantReasons:   []string{"jina:", "direct:", "HTTP 403", "wayback:", "no snapshot"},
			unwantReasons: []string{"github:"}, // skipped steps are not listed
		},
		{
			name:        "CDX header row only",
			target:      chainTarget,
			wayback:     bodyHandler(`[["timestamp"]]`),
			wantReasons: []string{"jina:", "direct:", "wayback: no snapshot"},
		},
		{
			name:        "CDX invalid JSON",
			target:      chainTarget,
			wayback:     bodyHandler(`not json`),
			wantReasons: []string{"jina:", "direct:", "wayback: no snapshot"},
		},
		{
			name:        "CDX non-200",
			target:      chainTarget,
			wayback:     statusHandler(http.StatusServiceUnavailable),
			wantReasons: []string{"jina:", "direct:", "wayback: no snapshot"},
		},
		{
			name:        "CDX timestamp not 14 digits",
			target:      chainTarget,
			wayback:     bodyHandler(`[["timestamp"],["2025"]]`),
			wantReasons: []string{"jina:", "direct:", "wayback: no snapshot"},
		},
		{
			name:        "CDX last row has no fields",
			target:      chainTarget,
			wayback:     bodyHandler(`[["timestamp"],[]]`),
			wantReasons: []string{"jina:", "direct:", "wayback: no snapshot"},
		},
		{
			name:   "snapshot non-200",
			target: chainTarget,
			wayback: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cdx/search/cdx" {
					_, _ = io.WriteString(w, cdxSnapshotJSON)
					return
				}
				w.WriteHeader(http.StatusNotFound)
			},
			wantReasons: []string{"jina:", "direct:", "wayback:", "snapshot HTTP 404"},
		},
		{
			name:   "snapshot non-HTML content type",
			target: chainTarget,
			wayback: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cdx/search/cdx" {
					_, _ = io.WriteString(w, cdxSnapshotJSON)
					return
				}
				w.Header().Set("Content-Type", "application/pdf")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, "%PDF-1.7 "+strings.Repeat("binary ", 50))
			},
			wantReasons: []string{"jina:", "direct:", "wayback:", "not HTML"},
		},
		{
			name:   "snapshot is HTML but extracts nothing",
			target: chainTarget,
			wayback: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cdx/search/cdx" {
					_, _ = io.WriteString(w, cdxSnapshotJSON)
					return
				}
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `<!DOCTYPE html><html><head></head><body><div id="root"></div><script src="/bundle.js"></script></body></html>`)
			},
			wantReasons: []string{"jina:", "direct:", "wayback:", "no content extracted"},
		},
		{
			name:        "GitHub repo root lists the github step too",
			target:      "https://github.com/owner/repo",
			github:      statusHandler(http.StatusNotFound),
			wayback:     bodyHandler(cdxNoSnapshotJSON),
			wantReasons: []string{"github:", "HTTP 404", "jina:", "direct:", "wayback:"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			jina, _ := newCountingServer(t, statusHandler(http.StatusInternalServerError))
			wayback, _ := newCountingServer(t, tt.wayback)
			githubHandler := tt.github
			if githubHandler == nil {
				githubHandler = statusHandler(http.StatusNotFound)
			}
			github, _ := newCountingServer(t, githubHandler)
			direct, _ := newDirectStub(t, http.StatusForbidden, "text/html", "<html><body>Forbidden</body></html>")

			sc := New()
			sc.SetBaseURL(jina.URL + "/")
			sc.SetGitHubBaseURL(github.URL)
			sc.SetWaybackBaseURL(wayback.URL)
			sc.SetDirectClient(direct)

			result, err := sc.Scrape(context.Background(), tt.target)
			if err == nil {
				t.Fatal("Scrape: expected an error when every step fails, got nil")
			}
			if result == nil || result.OK {
				t.Fatalf("result = %+v, want non-nil with OK=false", result)
			}
			if !errors.Is(err, ErrScrapeFailed) {
				t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
			}
			msg := err.Error()
			if !strings.Contains(msg, tt.target) {
				t.Errorf("error does not name the URL %q: %q", tt.target, msg)
			}
			for _, want := range tt.wantReasons {
				if !strings.Contains(msg, want) {
					t.Errorf("error does not contain %q: %q", want, msg)
				}
			}
			for _, unwant := range tt.unwantReasons {
				if strings.Contains(msg, unwant) {
					t.Errorf("error contains %q, want it absent: %q", unwant, msg)
				}
			}
			// Reasons are listed in chain order.
			ji, di, wi := strings.Index(msg, "jina:"), strings.Index(msg, "direct:"), strings.Index(msg, "wayback:")
			if ji < 0 || ji > di || di > wi {
				t.Errorf("step reasons out of chain order (jina=%d direct=%d wayback=%d): %q", ji, di, wi, msg)
			}
			if gi := strings.Index(msg, "github:"); gi >= 0 && gi > ji {
				t.Errorf("github reason listed after jina: %q", msg)
			}
		})
	}
}

// TestChain_WaybackCDXTransportErrorIsNoSnapshot covers the CDX request's
// own transport-error path (wayback.go's waybackSnapshotTimestamp: a
// non-nil error from httpClient.Do, not a bad status or body), by pointing
// SetWaybackBaseURL at a server that is already closed.
func TestChain_WaybackCDXTransportErrorIsNoSnapshot(t *testing.T) {
	closedWayback := httptest.NewServer(http.NotFoundHandler())
	closedWayback.Close()

	jina, _ := newCountingServer(t, statusHandler(http.StatusInternalServerError))
	direct, _ := newDirectStub(t, http.StatusForbidden, "text/html", "<html><body>Forbidden</body></html>")

	sc := New()
	sc.SetBaseURL(jina.URL + "/")
	sc.SetDirectClient(direct)
	sc.SetWaybackBaseURL(closedWayback.URL)

	result, err := sc.Scrape(context.Background(), chainTarget)
	if err == nil {
		t.Fatal("Scrape: expected an error, got nil")
	}
	if result == nil || result.OK {
		t.Fatalf("result = %+v, want non-nil with OK=false", result)
	}
	if !errors.Is(err, ErrScrapeFailed) {
		t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
	}
	if !strings.Contains(err.Error(), "wayback: no snapshot") {
		t.Errorf("error does not contain %q: %q", "wayback: no snapshot", err.Error())
	}
}

// TestChain_WaybackUsesLastCDXRow proves the chain picks the LAST CDX row's
// timestamp, not the first, when the CDX API returns more than one
// snapshot row. waybackHandler fails the test if the snapshot request hits
// any path other than /web/<waybackTimestamp>id_/<target>, so this test
// would fail if the chain used the earlier "20200101000000" row instead.
func TestChain_WaybackUsesLastCDXRow(t *testing.T) {
	cdxMultiRow := `[["timestamp"],["20200101000000"],["` + waybackTimestamp + `"]]`

	jina, _ := newCountingServer(t, statusHandler(http.StatusInternalServerError))
	wayback, waybackCalls := newCountingServer(t, waybackHandler(t, chainTarget, cdxMultiRow, articleHTML))
	direct, _ := newDirectStub(t, http.StatusForbidden, "text/html", "<html><body>Forbidden</body></html>")

	sc := New()
	sc.SetBaseURL(jina.URL + "/")
	withOfflineFallbacks(t, sc)
	sc.SetWaybackBaseURL(wayback.URL)
	sc.SetDirectClient(direct)

	result, err := sc.Scrape(context.Background(), chainTarget)
	if err != nil {
		t.Fatalf("Scrape: %v", err)
	}
	if !result.OK {
		t.Fatalf("OK = false, want true: %+v", result)
	}
	if result.Source != "wayback" {
		t.Errorf("Source = %q, want %q", result.Source, "wayback")
	}
	if !strings.Contains(result.Content, articleSentence) {
		t.Errorf("Content does not contain the article sentence %q:\n%s", articleSentence, result.Content)
	}
	if n := waybackCalls.Load(); n != 2 {
		t.Errorf("Wayback calls = %d, want 2 (CDX query + snapshot at the last row's timestamp)", n)
	}
}

func TestChain_DirectRejectsNonHTML(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		body        string
	}{
		{"pdf", "application/pdf", "%PDF-1.7 " + strings.Repeat("binary ", 200)},
		{"json", "application/json", `{"text":"` + strings.Repeat("a", 800) + `"}`},
		{"png", "image/png", strings.Repeat("\x89PNG", 300)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			jina, _ := newCountingServer(t, statusHandler(http.StatusInternalServerError))
			wayback, waybackCalls := newCountingServer(t, bodyHandler(cdxNoSnapshotJSON))
			direct, directCalls := newDirectStub(t, http.StatusOK, tt.contentType, tt.body)

			sc := New()
			sc.SetBaseURL(jina.URL + "/")
			withOfflineFallbacks(t, sc)
			sc.SetWaybackBaseURL(wayback.URL)
			sc.SetDirectClient(direct)

			result, err := sc.Scrape(context.Background(), chainTarget)
			if err == nil {
				t.Fatal("Scrape: expected an error, got nil")
			}
			if result == nil || result.OK {
				t.Fatalf("result = %+v, want non-nil with OK=false", result)
			}
			if !errors.Is(err, ErrScrapeFailed) {
				t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
			}
			if !strings.Contains(err.Error(), "direct: not HTML") {
				t.Errorf("error does not contain %q: %q", "direct: not HTML", err.Error())
			}
			if n := directCalls.Load(); n != 1 {
				t.Errorf("direct calls = %d, want 1", n)
			}
			if n := waybackCalls.Load(); n == 0 {
				t.Error("Wayback was never called; the chain must continue after a non-HTML direct response")
			}
		})
	}
}

func TestChain_CancelledContextStops(t *testing.T) {
	t.Run("cancelled during the jina step", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		jina, _ := newCountingServer(t, func(_ http.ResponseWriter, r *http.Request) {
			// Shutdown arrives while Jina is in flight; hang until the
			// client gives up on the request.
			cancel()
			<-r.Context().Done()
		})
		wayback, waybackCalls := newCountingServer(t, waybackHandler(t, chainTarget, cdxSnapshotJSON, articleHTML))
		direct, directCalls := newDirectStub(t, http.StatusOK, "text/html", articleHTML)

		sc := New()
		sc.SetBaseURL(jina.URL + "/")
		withOfflineFallbacks(t, sc)
		sc.SetWaybackBaseURL(wayback.URL)
		sc.SetDirectClient(direct)

		result, err := sc.Scrape(ctx, chainTarget)
		if err == nil {
			t.Fatal("Scrape: expected an error, got nil")
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("errors.Is(err, context.Canceled) = false; err = %v", err)
		}
		if result != nil && result.OK {
			t.Errorf("result.OK = true, want false: %+v", result)
		}
		if n := directCalls.Load(); n != 0 {
			t.Errorf("direct calls = %d, want 0 after cancellation", n)
		}
		if n := waybackCalls.Load(); n != 0 {
			t.Errorf("Wayback calls = %d, want 0 after cancellation", n)
		}
	})

	t.Run("cancelled during the direct step", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		jina, jinaCalls := newCountingServer(t, statusHandler(http.StatusInternalServerError))
		github, githubCalls := newCountingServer(t, statusHandler(http.StatusNotFound))
		wayback, waybackCalls := newCountingServer(t, waybackHandler(t, chainTarget, cdxSnapshotJSON, articleHTML))

		var directCalls atomic.Int32
		direct := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			directCalls.Add(1)
			// Shutdown arrives while the direct fetch is in flight; hang
			// until the client gives up on the request.
			cancel()
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}

		sc := New()
		sc.SetBaseURL(jina.URL + "/")
		sc.SetGitHubBaseURL(github.URL)
		sc.SetWaybackBaseURL(wayback.URL)
		sc.SetDirectClient(direct)

		result, err := sc.Scrape(ctx, chainTarget)
		if err == nil {
			t.Fatal("Scrape: expected an error, got nil")
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("errors.Is(err, context.Canceled) = false; err = %v", err)
		}
		if result != nil && result.OK {
			t.Errorf("result.OK = true, want false: %+v", result)
		}
		if n := githubCalls.Load(); n != 0 {
			t.Errorf("GitHub calls = %d, want 0 for a non-GitHub URL", n)
		}
		if n := jinaCalls.Load(); n != 1 {
			t.Errorf("Jina calls = %d, want 1 (it fails fast, before cancellation)", n)
		}
		if n := directCalls.Load(); n != 1 {
			t.Errorf("direct calls = %d, want 1", n)
		}
		if n := waybackCalls.Load(); n != 0 {
			t.Errorf("Wayback calls = %d, want 0 after cancellation during the direct step", n)
		}
	})

	t.Run("cancelled before scraping", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		jina, jinaCalls := newCountingServer(t, bodyHandler(realisticArticle))
		github, githubCalls := newCountingServer(t, statusHandler(http.StatusNotFound))
		wayback, waybackCalls := newCountingServer(t, waybackHandler(t, chainTarget, cdxSnapshotJSON, articleHTML))
		direct, directCalls := newDirectStub(t, http.StatusOK, "text/html", articleHTML)

		sc := New()
		sc.SetBaseURL(jina.URL + "/")
		sc.SetGitHubBaseURL(github.URL)
		sc.SetWaybackBaseURL(wayback.URL)
		sc.SetDirectClient(direct)

		result, err := sc.Scrape(ctx, chainTarget)
		if err == nil {
			t.Fatal("Scrape: expected an error, got nil")
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("errors.Is(err, context.Canceled) = false; err = %v", err)
		}
		if result != nil && result.OK {
			t.Errorf("result.OK = true, want false: %+v", result)
		}
		if n := githubCalls.Load(); n != 0 {
			t.Errorf("GitHub calls = %d, want 0 after cancellation", n)
		}
		if n := jinaCalls.Load(); n != 0 {
			t.Errorf("Jina calls = %d, want 0 after cancellation", n)
		}
		if n := directCalls.Load(); n != 0 {
			t.Errorf("direct calls = %d, want 0 after cancellation", n)
		}
		if n := waybackCalls.Load(); n != 0 {
			t.Errorf("Wayback calls = %d, want 0 after cancellation", n)
		}
	})
}

func TestChain_YouTubeSkipsChain(t *testing.T) {
	ytSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(transcriptResponse{Content: "youtube transcript", Lang: "en"})
	}))
	t.Cleanup(ytSrv.Close)

	jina, jinaCalls := newCountingServer(t, bodyHandler(realisticArticle))
	github, githubCalls := newCountingServer(t, statusHandler(http.StatusNotFound))
	wayback, waybackCalls := newCountingServer(t, statusHandler(http.StatusNotFound))
	direct, directCalls := countingDirectClient()

	sc := New()
	sc.SetBaseURL(jina.URL + "/")
	sc.SetGitHubBaseURL(github.URL)
	sc.SetWaybackBaseURL(wayback.URL)
	sc.SetDirectClient(direct)
	yt := NewYouTubeClient("test-key")
	yt.SetBaseURL(ytSrv.URL)
	sc.SetYouTubeClient(yt)

	result, err := sc.Scrape(context.Background(), "https://www.youtube.com/watch?v=abc123")
	if err != nil {
		t.Fatalf("Scrape: %v", err)
	}
	if result.Source != "supadata" {
		t.Errorf("Source = %q, want %q", result.Source, "supadata")
	}
	if result.Content != "youtube transcript" {
		t.Errorf("Content = %q, want %q", result.Content, "youtube transcript")
	}
	for name, calls := range map[string]*atomic.Int32{
		"Jina": jinaCalls, "GitHub": githubCalls, "Wayback": waybackCalls, "direct": directCalls,
	} {
		if n := calls.Load(); n != 0 {
			t.Errorf("%s calls = %d, want 0 for a YouTube URL with a YouTubeClient", name, n)
		}
	}
}

func TestChain_InvalidURLRunsNoStep(t *testing.T) {
	tests := []string{
		"ftp://example.com/a",
		"not a url",
		"file:///etc/passwd",
		"http://[::1",
	}

	for _, target := range tests {
		t.Run(target, func(t *testing.T) {
			jina, jinaCalls := newCountingServer(t, bodyHandler(realisticArticle))
			github, githubCalls := newCountingServer(t, statusHandler(http.StatusNotFound))
			wayback, waybackCalls := newCountingServer(t, bodyHandler(cdxSnapshotJSON))
			direct, directCalls := countingDirectClient()

			sc := New()
			sc.SetBaseURL(jina.URL + "/")
			sc.SetGitHubBaseURL(github.URL)
			sc.SetWaybackBaseURL(wayback.URL)
			sc.SetDirectClient(direct)

			result, err := sc.Scrape(context.Background(), target)
			if err == nil {
				t.Fatal("Scrape: expected an error, got nil")
			}
			if result == nil || result.OK {
				t.Fatalf("result = %+v, want non-nil with OK=false", result)
			}
			if !errors.Is(err, ErrScrapeFailed) {
				t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
			}
			for name, calls := range map[string]*atomic.Int32{
				"Jina": jinaCalls, "GitHub": githubCalls, "Wayback": waybackCalls, "direct": directCalls,
			} {
				if n := calls.Load(); n != 0 {
					t.Errorf("%s calls = %d, want 0 for an invalid URL", name, n)
				}
			}
		})
	}
}

// TestDirect_RefusesPrivateAddress uses the default (guarded) direct client:
// SetDirectClient is deliberately not called.
func TestDirect_RefusesPrivateAddress(t *testing.T) {
	target, targetCalls := newCountingServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, articleHTML)
	})
	port := target.URL[strings.LastIndex(target.URL, ":")+1:]

	tests := []struct {
		name string
		url  string
	}{
		{"loopback IP", target.URL + "/x"},
		{"localhost name", "http://localhost:" + port + "/x"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			jina, _ := newCountingServer(t, statusHandler(http.StatusInternalServerError))
			wayback, _ := newCountingServer(t, bodyHandler(cdxNoSnapshotJSON))

			sc := New()
			sc.SetBaseURL(jina.URL + "/")
			sc.SetWaybackBaseURL(wayback.URL)

			result, err := sc.Scrape(context.Background(), tt.url)
			if err == nil {
				t.Fatal("Scrape: expected an error, got nil")
			}
			if result == nil || result.OK {
				t.Fatalf("result = %+v, want non-nil with OK=false", result)
			}
			if !errors.Is(err, ErrScrapeFailed) {
				t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
			}
			msg := err.Error()
			if !strings.Contains(msg, "direct:") {
				t.Errorf("error does not contain %q: %q", "direct:", msg)
			}
			if !strings.Contains(msg, "private address") {
				t.Errorf("error does not contain %q: %q", "private address", msg)
			}
			if !strings.Contains(msg, "wayback:") {
				t.Errorf("error does not contain %q (other steps still run): %q", "wayback:", msg)
			}
			if n := targetCalls.Load(); n != 0 {
				t.Errorf("private target handler hit %d times, want 0", n)
			}
		})
	}
}
