package scraper

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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
}

// newJinaStub returns a Jina Reader stub that records the Authorization header
// of the last request it served.
func newJinaStub(t *testing.T) (*httptest.Server, *authRecord) {
	t.Helper()
	rec := &authRecord{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, rec.present = r.Header["Authorization"]
		rec.header = r.Header.Get("Authorization")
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
		})
	}
}
