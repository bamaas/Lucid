package scraper

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// padTo pads s with filler text until it is at least n runes long.
func padTo(s string, n int) string {
	for len([]rune(s)) < n {
		s += " padding text to reach the target length for this test case."
	}
	return s
}

// paddedArticle returns real prose of at least n runes, with extra inserted
// near the start, for tests that need a body clearly above a given rule's
// threshold.
func paddedArticle(n int, extra string) string {
	s := "# A Real Article\n\n"
	if extra != "" {
		s += extra + " "
	}
	for len([]rune(s)) < n {
		s += "This is real prose about a topic, written in full sentences, not a stub or an error page. "
	}
	return s
}

func TestIssue115_JunkBodyIsNotOK(t *testing.T) {
	var scriptLines []string
	for i := 0; i < 40; i++ {
		scriptLines = append(scriptLines, "const x = function() {")
	}
	scriptBody := strings.Join(scriptLines, "\n")

	tests := []struct {
		name       string
		body       string
		wantReason string // substring of content_check.go's reason text
	}{
		{"empty body", "", "content too short"},
		{"whitespace only", "   \n\n\t  ", "content too short"},
		{"short stub", "# Title\n\nshort", "content too short"},
		{
			// This body is under minContentChars (200), so rule 1 ("too
			// short") fires before rule 2 ever checks for a block marker.
			"reddit block page",
			"You've been blocked by network security.\n\nTo continue, log in to your Reddit account or use your developer token",
			"content too short",
		},
		{
			// Padded above the 200-char floor (but below the 2000-char
			// block-marker cap) so rule 2 actually fires: the "reddit block
			// page" case above never reaches the marker check because its
			// body is too short on its own.
			"reddit block page padded above the length floor",
			padTo("You've been blocked by network security.\n\nTo continue, log in to your Reddit account or use your developer token", 400),
			`block page detected ("blocked by network security")`,
		},
		{
			"cloudflare interstitial padded to ~800 chars",
			padTo("Just a moment...\n\nEnable JavaScript and cookies to continue", 800),
			`block page detected ("just a moment...")`,
		},
		{
			"vercel security checkpoint",
			padTo("Vercel Security Checkpoint\n\nVerifying you are human before granting access.", 600),
			`block page detected ("vercel security checkpoint")`,
		},
		{
			"captcha page ~500 chars",
			padTo("Please complete the CAPTCHA to prove you are not a robot.", 500),
			`block page detected ("complete the captcha")`,
		},
		{
			"jina 403 warning header ~300 chars",
			padTo("Warning: Target URL returned error 403: Forbidden", 300),
			`block page detected ("target url returned error")`,
		},
		{"40 lines of unfenced javascript", scriptBody, "content looks like script code"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			sc := New()
			sc.SetBaseURL(srv.URL + "/")
			withOfflineFallbacks(t, sc)

			const targetURL = "https://example.com/a"
			result, err := sc.Scrape(context.Background(), targetURL)
			if err == nil {
				t.Fatal("expected error")
			}
			if result == nil || result.OK {
				t.Fatalf("expected OK=false, got %+v", result)
			}
			if !errors.Is(err, ErrScrapeFailed) {
				t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
			}
			if !strings.Contains(err.Error(), tt.wantReason) {
				t.Errorf("expected error to contain %q, got %q", tt.wantReason, err.Error())
			}
			if !strings.Contains(err.Error(), targetURL) {
				t.Errorf("expected error to name the scraped URL %q, got %q", targetURL, err.Error())
			}
		})
	}
}

func TestScrape_ValidContentIsOK(t *testing.T) {
	var fenced strings.Builder
	fenced.WriteString(paddedArticle(300, "A tutorial explaining a small function."))
	fenced.WriteString("\n\n```js\n")
	for i := 0; i < 40; i++ {
		fenced.WriteString("const x = function() {\n")
	}
	fenced.WriteString("```\n")

	tests := []struct {
		name string
		body string
	}{
		{
			"long article mentioning captcha",
			paddedArticle(2500, "This article never got blocked by a captcha check, it just discusses the concept academically."),
		},
		{
			// A reCAPTCHA footer badge is common boilerplate on contact/
			// landing pages, not a block page; the markers must not be a
			// bare "captcha" (regression for #115 review: false positive).
			"short page with reCAPTCHA footer badge, under 2000 chars",
			paddedArticle(900, "This site is protected by reCAPTCHA and the Google Privacy Policy and Terms of Service apply."),
		},
		{
			// Ordinary prose use of "just a moment" (no ellipsis) must not
			// be mistaken for Cloudflare's "Just a moment..." interstitial
			// title (regression for #115 review: false positive).
			"short page using \"just a moment\" in ordinary prose, under 2000 chars",
			paddedArticle(900, "Setup takes just a moment to complete once you've installed the dependencies."),
		},
		{"tutorial with code inside a fence", fenced.String()},
		{"just above the 200 char minimum", strings.Repeat("x", 250)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			sc := New()
			sc.SetBaseURL(srv.URL + "/")
			withOfflineFallbacks(t, sc)

			result, err := sc.Scrape(context.Background(), "https://example.com/a")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !result.OK {
				t.Fatalf("expected OK=true, got %+v", result)
			}
			if result.Content != tt.body {
				t.Errorf("content was modified by the check: got %d bytes, want %d", len(result.Content), len(tt.body))
			}
		})
	}
}

func TestScrape_FailuresWrapErrScrapeFailed(t *testing.T) {
	assertScrapeFailed := func(t *testing.T, baseURL string) {
		t.Helper()
		sc := New()
		sc.SetBaseURL(baseURL)
		withOfflineFallbacks(t, sc)

		result, err := sc.Scrape(context.Background(), "https://example.com/a")
		if err == nil {
			t.Fatal("expected error")
		}
		if result == nil || result.OK {
			t.Fatalf("expected OK=false, got %+v", result)
		}
		if !errors.Is(err, ErrScrapeFailed) {
			t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
		}
	}

	t.Run("500", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		assertScrapeFailed(t, srv.URL+"/")
	})

	t.Run("404", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()
		assertScrapeFailed(t, srv.URL+"/")
	})

	t.Run("429", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()
		assertScrapeFailed(t, srv.URL+"/")
	})

	t.Run("connection refused", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
		srv.Close() // closed before any request: connection refused
		assertScrapeFailed(t, srv.URL+"/")
	})

	t.Run("invalid scheme", func(t *testing.T) {
		sc := New()
		result, err := sc.Scrape(context.Background(), "ftp://example.com/a")
		if err == nil {
			t.Fatal("expected error")
		}
		if result == nil || result.OK {
			t.Fatalf("expected OK=false, got %+v", result)
		}
		if !errors.Is(err, ErrScrapeFailed) {
			t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
		}
	})

	t.Run("request build error", func(t *testing.T) {
		// targetURL alone parses fine (passes the scheme check), but
		// appending it to a baseURL containing a raw control character makes
		// the combined jinaURL fail url.Parse inside
		// http.NewRequestWithContext — "net/url: invalid control character
		// in URL" — exercising the request-creation error path distinct
		// from a transport or response failure.
		sc := New()
		sc.SetBaseURL("http://example.com/\x7f")
		withOfflineFallbacks(t, sc)

		result, err := sc.Scrape(context.Background(), "https://example.com/a")
		if err == nil {
			t.Fatal("expected error")
		}
		if result == nil || result.OK {
			t.Fatalf("expected OK=false, got %+v", result)
		}
		if !errors.Is(err, ErrScrapeFailed) {
			t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
		}
		if !strings.Contains(err.Error(), "creating jina request") {
			t.Errorf("expected error to mention request creation, got %q", err.Error())
		}
	})

	t.Run("body read error", func(t *testing.T) {
		// A Content-Length that promises more bytes than are actually
		// written, followed by the handler returning (which closes the
		// connection), makes io.ReadAll(resp.Body) fail with "unexpected
		// EOF" after a 200 status — exercising the response-body-read error
		// path distinct from the transport (Do) and status-code paths.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "1000000")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("short body, far less than the declared Content-Length"))
		}))
		defer srv.Close()

		sc := New()
		sc.SetBaseURL(srv.URL + "/")
		withOfflineFallbacks(t, sc)

		result, err := sc.Scrape(context.Background(), "https://example.com/a")
		if err == nil {
			t.Fatal("expected error")
		}
		if result == nil || result.OK {
			t.Fatalf("expected OK=false, got %+v", result)
		}
		if !errors.Is(err, ErrScrapeFailed) {
			t.Errorf("errors.Is(err, ErrScrapeFailed) = false; err = %v", err)
		}
		if !strings.Contains(err.Error(), "reading jina response") {
			t.Errorf("expected error to mention reading the response, got %q", err.Error())
		}
	})
}

func TestScrape_CancelledContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("irrelevant"))
	}))
	defer srv.Close()

	sc := New()
	sc.SetBaseURL(srv.URL + "/")
	withOfflineFallbacks(t, sc)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result, err := sc.Scrape(ctx, "https://example.com/a")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("errors.Is(err, context.Canceled) = false; err = %v", err)
	}
	if result == nil || result.OK {
		t.Fatalf("expected a non-nil result with OK=false, got %+v", result)
	}
}

// realisticArticle is long enough (>= 200 chars) to pass any content-length
// sanity check on scraped pages.
const realisticArticle = `# Understanding Context Windows in Large Language Models

Large language models process text in a fixed-size context window. Everything
the model can "see" at once has to fit inside that window, which is why
retrieval, summarisation and careful prompt construction matter so much when
working with long documents or large knowledge bases.
`

type authRecord struct {
	header  string
	present bool
	accept  string
}

// newJinaStub returns a Jina Reader stub that records the Authorization and
// Accept headers of the last request it served.
func newJinaStub(t *testing.T) (*httptest.Server, *authRecord) {
	t.Helper()
	rec := &authRecord{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, rec.present = r.Header["Authorization"]
		rec.header = r.Header.Get("Authorization")
		rec.accept = r.Header.Get("Accept")
		_, _ = fmt.Fprint(w, realisticArticle)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func TestScrape_JinaAPIKeySendsBearer(t *testing.T) {
	srv, rec := newJinaStub(t)

	sc := New()
	sc.SetBaseURL(srv.URL + "/")
	withOfflineFallbacks(t, sc)
	sc.SetJinaAPIKey("k123")

	if _, err := sc.Scrape(context.Background(), "https://example.com/article"); err != nil {
		t.Fatalf("Scrape: %v", err)
	}
	if rec.header != "Bearer k123" {
		t.Errorf("Authorization = %q, want %q", rec.header, "Bearer k123")
	}
	if rec.accept != "text/markdown" {
		t.Errorf("Accept = %q, want %q", rec.accept, "text/markdown")
	}
}

func TestScrape_NoJinaAPIKeyNoAuthHeader(t *testing.T) {
	tests := []struct {
		name  string
		setup func(sc *Scraper)
	}{
		{name: "setter never called", setup: func(*Scraper) {}},
		{name: "empty key", setup: func(sc *Scraper) { sc.SetJinaAPIKey("") }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, rec := newJinaStub(t)

			sc := New()
			sc.SetBaseURL(srv.URL + "/")
			withOfflineFallbacks(t, sc)
			tt.setup(sc)

			if _, err := sc.Scrape(context.Background(), "https://example.com/article"); err != nil {
				t.Fatalf("Scrape: %v", err)
			}
			if rec.present {
				t.Errorf("Authorization header present (%q), want none", rec.header)
			}
			if rec.accept != "text/markdown" {
				t.Errorf("Accept = %q, want %q", rec.accept, "text/markdown")
			}
		})
	}
}

// TestScrape_JinaAPIKeyNotLeakedOnError verifies that a Jina failure (e.g. a
// 401 for a revoked key) produces a normal scrape error whose message
// contains the status code but never the key, and that the key never
// appears in the request URL either.
func TestScrape_JinaAPIKeyNotLeakedOnError(t *testing.T) {
	const key = "k123"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.String(), key) {
			t.Errorf("request URL contains the API key: %q", r.URL.String())
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)

	sc := New()
	sc.SetBaseURL(srv.URL + "/")
	sc.SetJinaAPIKey(key)
	withOfflineFallbacks(t, sc)

	_, err := sc.Scrape(context.Background(), "https://example.com/article")
	if err == nil {
		t.Fatal("Scrape: expected an error for a 401 response, got nil")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Errorf("error = %q, want it to contain %q", err.Error(), "401")
	}
	if strings.Contains(err.Error(), key) {
		t.Errorf("error leaks the Jina API key: %q", err.Error())
	}
}
