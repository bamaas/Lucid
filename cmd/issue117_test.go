package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lucidvault/internal/scraper"
)

// TestIssue117_DeleteFailureDoesNotReprocessItemInSameCycle: when an inbox
// item is processed successfully but its file cannot be deleted, processInbox
// must handle it once, skip it for the rest of the cycle, give the other inbox
// items their turn, and return on its own instead of looping until ctx ends.
func TestIssue117_DeleteFailureDoesNotReprocessItemInSameCycle(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses the read-only inbox directory permission check")
	}

	tmpDir, db, v, _, _ := setupTestEnv(t)

	const (
		firstURL     = "https://example.com/issue117-first"
		secondURL    = "https://example.com/issue117-second"
		firstMarker  = "ISSUE117-FIRST-MARKER"
		secondMarker = "ISSUE117-SECOND-MARKER"
	)

	// Stub scraper: a real Jina-backed scraper pointed at a local server that
	// counts hits per inbox item and tags each scrape with a marker, so the
	// backend can tell which item a request belongs to.
	var firstScrapes, secondScrapes atomic.Int32
	scrapeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		marker := ""
		switch {
		case strings.Contains(r.URL.Path, "issue117-first"):
			firstScrapes.Add(1)
			marker = firstMarker
		case strings.Contains(r.URL.Path, "issue117-second"):
			secondScrapes.Add(1)
			marker = secondMarker
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(scrapedContentFixture + "\n\n" + marker + "\n"))
	}))
	t.Cleanup(scrapeServer.Close)

	sc := scraper.New()
	sc.SetBaseURL(scrapeServer.URL + "/")
	offlineScrapeFallbacks(t, sc)

	// Fake Enrichment Backend counting requests in total and per item.
	var backendCalls, firstEnriches, secondEnriches atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backendCalls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), firstMarker) {
			firstEnriches.Add(1)
		}
		if strings.Contains(string(body), secondMarker) {
			secondEnriches.Add(1)
		}
		writeChatCompletion(t, w, validWikiResponse)
	}))
	t.Cleanup(backend.Close)

	en := (&fakeBackend{srv: backend}).client()

	writeInboxFile(t, tmpDir, "a-first.md", firstURL+"\n")
	writeInboxFile(t, tmpDir, "b-second.md", secondURL+"\n")

	// Files inside stay readable, but os.Remove fails with EACCES. raw/,
	// wiki/ and index.md live outside inbox/ and stay writable.
	inboxDir := filepath.Join(tmpDir, "inbox")
	if err := os.Chmod(inboxDir, 0o555); err != nil {
		t.Fatalf("chmod inbox read-only: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(inboxDir, 0o755) })

	// The timeout only bounds the endless loop of the current bug so the test
	// ends deterministically; a correct processInbox returns long before it.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	processInbox(ctx, sc, en, db, v)

	if err := ctx.Err(); err != nil {
		t.Errorf("expected processInbox to return before the context deadline "+
			"(the inbox item should be handled once and skipped after the Delete failure), but ctx.Err() = %v", err)
	}

	if got := firstScrapes.Load(); got != 1 {
		t.Errorf("scraper called %d times for the first item, want 1 (it must not be re-processed after the Delete failure)", got)
	}
	if got := firstEnriches.Load(); got != 1 {
		t.Errorf("backend called %d times for the first item, want 1 (it must not be re-processed after the Delete failure)", got)
	}

	// No starvation: the second item also gets its single turn in this cycle.
	if got := secondScrapes.Load(); got != 1 {
		t.Errorf("scraper called %d times for the second item, want 1 (it was starved by the first item)", got)
	}
	if got := secondEnriches.Load(); got != 1 {
		t.Errorf("backend called %d times for the second item, want 1 (it was starved by the first item)", got)
	}
	if got := backendCalls.Load(); got != 2 {
		t.Errorf("backend called %d times in total, want 2 (once per inbox item)", got)
	}
}
