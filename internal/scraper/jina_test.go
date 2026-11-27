package scraper

import (
	"context"
	"errors"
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
		name string
		body string
	}{
		{"empty body", ""},
		{"whitespace only", "   \n\n\t  "},
		{"short stub", "# Title\n\nshort"},
		{
			"reddit block page",
			"You've been blocked by network security.\n\nTo continue, log in to your Reddit account or use your developer token",
		},
		{
			"cloudflare interstitial padded to ~800 chars",
			padTo("Just a moment...\n\nEnable JavaScript and cookies to continue", 800),
		},
		{
			"vercel security checkpoint",
			padTo("Vercel Security Checkpoint\n\nVerifying you are human before granting access.", 600),
		},
		{
			"captcha page ~500 chars",
			padTo("Please complete the CAPTCHA to prove you are not a robot.", 500),
		},
		{
			"jina 403 warning header ~300 chars",
			padTo("Warning: Target URL returned error 403: Forbidden", 300),
		},
		{"40 lines of unfenced javascript", scriptBody},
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
}

func TestScrape_CancelledContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("irrelevant"))
	}))
	defer srv.Close()

	sc := New()
	sc.SetBaseURL(srv.URL + "/")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := sc.Scrape(ctx, "https://example.com/a")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("errors.Is(err, context.Canceled) = false; err = %v", err)
	}
}
