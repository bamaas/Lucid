package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"lucidvault/internal/enrich"
	"lucidvault/internal/inbox"
	"lucidvault/internal/scraper"
	"lucidvault/internal/vault"
)

// redditBlockPageBody is the exact block-page text from
// docs/plans/plan-scrape-failure-keeps-inbox-item.md's test spec.
const redditBlockPageBody = "You've been blocked by network security.\n\n" +
	"To continue, log in to your Reddit account or use your developer token"

// TestIssue115_ScrapeFailureKeepsInboxItem pins ADR-032: a scrape that fails
// (transport error or junk 200 body) never writes a stub page. The inbox
// item survives, with an attempt recorded in its frontmatter.
func TestIssue115_ScrapeFailureKeepsInboxItem(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name: "jina 500",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
		},
		{
			name: "200 block page",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(redditBlockPageBody))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir, db, v, _, en := setupTestEnv(t)

			jinaServer := httptest.NewServer(http.HandlerFunc(tt.handler))
			t.Cleanup(jinaServer.Close)
			sc := scraper.New()
			sc.SetBaseURL(jinaServer.URL + "/")

			writeInboxFile(t, tmpDir, "a.md", "https://example.com/a\n")

			ctx := context.Background()
			processInbox(ctx, sc, en, db, v)

			inboxPath := filepath.Join(tmpDir, "inbox", "a.md")
			if _, err := os.Stat(inboxPath); err != nil {
				t.Fatalf("expected inbox/a.md to survive a scrape failure: %v", err)
			}

			if _, err := os.Stat(filepath.Join(tmpDir, "raw", "a.md")); !os.IsNotExist(err) {
				t.Errorf("expected no raw page to be written")
			}
			if _, err := os.Stat(filepath.Join(tmpDir, "wiki", "a.md")); !os.IsNotExist(err) {
				t.Errorf("expected no wiki page to be written")
			}

			processed, err := db.IsProcessedByURL(vault.NormalizeURL("https://example.com/a"))
			if err != nil {
				t.Fatalf("IsProcessedByURL: %v", err)
			}
			if processed {
				t.Error("expected URL to not be marked processed")
			}

			items, err := inbox.Scan(tmpDir)
			if err != nil {
				t.Fatalf("Scan: %v", err)
			}
			if len(items) != 1 {
				t.Fatalf("expected 1 inbox item, got %d", len(items))
			}
			if items[0].Attempts != 1 {
				t.Errorf("expected Attempts 1, got %d", items[0].Attempts)
			}

			content, err := os.ReadFile(inboxPath)
			if err != nil {
				t.Fatalf("ReadFile: %v", err)
			}
			assertContains(t, string(content), "last_error:")
		})
	}
}

// TestIssue115_RetryCapMovesToFailed pins ADR-032's retry cap: an inbox item
// that fails every cycle survives 4 cycles with a growing attempt count,
// then is parked in inbox/failed/ on the 5th, and a 6th run does not touch
// it (ScanNext never recurses into inbox/failed/).
func TestIssue115_RetryCapMovesToFailed(t *testing.T) {
	tmpDir, db, v, _, en := setupTestEnv(t)

	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(jinaServer.Close)
	sc := scraper.New()
	sc.SetBaseURL(jinaServer.URL + "/")

	writeInboxFile(t, tmpDir, "a.md", "https://example.com/a\n")

	ctx := context.Background()
	inboxPath := filepath.Join(tmpDir, "inbox", "a.md")
	failedPath := filepath.Join(tmpDir, "inbox", "failed", "a.md")

	for run := 1; run <= 4; run++ {
		processInbox(ctx, sc, en, db, v)

		if _, err := os.Stat(inboxPath); err != nil {
			t.Fatalf("run %d: expected inbox/a.md to still exist: %v", run, err)
		}

		items, err := inbox.Scan(tmpDir)
		if err != nil {
			t.Fatalf("run %d: Scan: %v", run, err)
		}
		if len(items) != 1 {
			t.Fatalf("run %d: expected 1 inbox item, got %d", run, len(items))
		}
		if items[0].Attempts != run {
			t.Errorf("run %d: expected Attempts %d, got %d", run, run, items[0].Attempts)
		}
	}

	// 5th run: moved to inbox/failed/.
	processInbox(ctx, sc, en, db, v)

	if _, err := os.Stat(inboxPath); !os.IsNotExist(err) {
		t.Error("expected inbox/a.md to be moved away after the 5th failure")
	}
	if _, err := os.Stat(failedPath); err != nil {
		t.Fatalf("expected inbox/failed/a.md to exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tmpDir, "raw", "a.md")); !os.IsNotExist(err) {
		t.Error("expected no raw page even after parking")
	}
	if _, err := os.Stat(filepath.Join(tmpDir, "wiki", "a.md")); !os.IsNotExist(err) {
		t.Error("expected no wiki page even after parking")
	}

	// 6th run: inbox/failed/ is never scanned, so nothing changes.
	processInbox(ctx, sc, en, db, v)

	if _, err := os.Stat(failedPath); err != nil {
		t.Fatalf("expected inbox/failed/a.md to remain untouched: %v", err)
	}
	content, err := os.ReadFile(failedPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	assertContains(t, string(content), "attempts: 5")
}

// TestIssue115_ScrapeFailureDoesNotStopCycle pins that a scrape failure is
// per-URL: it must not stop the rest of the poll cycle.
func TestIssue115_ScrapeFailureDoesNotStopCycle(t *testing.T) {
	tmpDir, db, v, _, en := setupTestEnv(t)

	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/https://example.com/fail" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(scrapedContentFixture))
	}))
	t.Cleanup(jinaServer.Close)
	sc := scraper.New()
	sc.SetBaseURL(jinaServer.URL + "/")

	writeInboxFile(t, tmpDir, "fail.md", "https://example.com/fail\n")
	writeInboxFile(t, tmpDir, "ok.md", "https://example.com/ok\n")

	ctx := context.Background()
	processInbox(ctx, sc, en, db, v)

	// The failing item stays with one recorded attempt.
	failPath := filepath.Join(tmpDir, "inbox", "fail.md")
	if _, err := os.Stat(failPath); err != nil {
		t.Fatalf("expected inbox/fail.md to survive: %v", err)
	}
	items, err := inbox.Scan(tmpDir)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 remaining inbox item, got %d", len(items))
	}
	if items[0].Attempts != 1 {
		t.Errorf("expected Attempts 1, got %d", items[0].Attempts)
	}

	// The second item was processed and deleted in the same cycle.
	if _, err := os.Stat(filepath.Join(tmpDir, "inbox", "ok.md")); !os.IsNotExist(err) {
		t.Error("expected inbox/ok.md to be deleted after successful processing")
	}
	processed, err := db.IsProcessedByURL(vault.NormalizeURL("https://example.com/ok"))
	if err != nil {
		t.Fatalf("IsProcessedByURL: %v", err)
	}
	if !processed {
		t.Error("expected https://example.com/ok to be processed in the same cycle")
	}
}

// TestIssue115_BackendUnavailableDoesNotCountAttempt pins that a good scrape
// followed by an unavailable Enrichment Backend keeps ADR-031's behaviour
// exactly: the file is left byte-for-byte unchanged, with no attempts key.
func TestIssue115_BackendUnavailableDoesNotCountAttempt(t *testing.T) {
	tmpDir, db, v, sc, _ := setupTestEnv(t)

	enrichServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"error":"no credits"}`))
	}))
	t.Cleanup(enrichServer.Close)
	en := enrich.NewClient("test-key", "test-model", 0, 0)
	en.SetBaseURL(enrichServer.URL)

	const original = "https://example.com/a\n"
	writeInboxFile(t, tmpDir, "a.md", original)

	ctx := context.Background()
	processInbox(ctx, sc, en, db, v)

	inboxPath := filepath.Join(tmpDir, "inbox", "a.md")
	content, err := os.ReadFile(inboxPath)
	if err != nil {
		t.Fatalf("expected inbox/a.md to survive: %v", err)
	}
	if string(content) != original {
		t.Errorf("expected inbox/a.md to be byte-for-byte unchanged, got %q", content)
	}
	assertNotContains(t, string(content), "attempts:")
}
