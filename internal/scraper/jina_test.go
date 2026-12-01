package scraper

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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
