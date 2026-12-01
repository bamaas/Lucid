package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
			offlineScrapeFallbacks(t, sc)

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
	offlineScrapeFallbacks(t, sc)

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
	processedAfter5, err := db.IsProcessedByURL(vault.NormalizeURL("https://example.com/a"))
	if err != nil {
		t.Fatalf("IsProcessedByURL: %v", err)
	}
	if processedAfter5 {
		t.Error("expected URL to never be marked processed, even after parking")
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

	entries, err := os.ReadDir(filepath.Join(tmpDir, "inbox"))
	if err != nil {
		t.Fatalf("ReadDir inbox: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".md") {
			t.Errorf("expected no .md files directly in inbox/ after the 6th run, found %q", e.Name())
		}
	}
	if _, err := os.Stat(filepath.Join(tmpDir, "inbox", "failed", "a-2.md")); !os.IsNotExist(err) {
		t.Error("expected no spurious collision file inbox/failed/a-2.md")
	}
}

// TestIssue115_ShutdownMidScrapeDoesNotCountAttempt pins the ordering of the
// two guards in processInbox's error branch (cmd/main.go): ctx.Err() is
// checked before errors.Is(err, scraper.ErrScrapeFailed), so a shutdown that
// happens while a scrape is in flight must never call inbox.RecordFailure.
func TestIssue115_ShutdownMidScrapeDoesNotCountAttempt(t *testing.T) {
	tmpDir, db, v, _, en := setupTestEnv(t)

	ctx, cancel := context.WithCancel(context.Background())

	jinaServer := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// Simulate a shutdown signal arriving while this scrape is in
		// flight, then hang until the client gives up on the request.
		cancel()
		<-r.Context().Done()
	}))
	t.Cleanup(jinaServer.Close)
	sc := scraper.New()
	sc.SetBaseURL(jinaServer.URL + "/")
	offlineScrapeFallbacks(t, sc)

	const original = "https://example.com/a\n"
	writeInboxFile(t, tmpDir, "a.md", original)

	processInbox(ctx, sc, en, db, v)

	inboxPath := filepath.Join(tmpDir, "inbox", "a.md")
	content, err := os.ReadFile(inboxPath)
	if err != nil {
		t.Fatalf("expected inbox/a.md to survive a mid-scrape shutdown: %v", err)
	}
	if string(content) != original {
		t.Errorf("expected inbox/a.md to be byte-for-byte unchanged, got %q", content)
	}
	assertNotContains(t, string(content), "attempts:")
}

// TestIssue115_CapComparisonParksOnOrAboveCap pins the `attempts >=
// inbox.MaxAttempts` comparison in cmd/main.go (not `==`): an inbox item
// whose frontmatter already records an attempt count at or above the cap is
// parked on its very next failure, not retried 5 more times from there.
func TestIssue115_CapComparisonParksOnOrAboveCap(t *testing.T) {
	tests := []struct {
		name            string
		initialAttempts int
		wantAttempts    int
	}{
		{"attempts already at cap", 5, 6},
		{"attempts already above cap", 7, 8},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir, db, v, _, en := setupTestEnv(t)

			jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(jinaServer.Close)
			sc := scraper.New()
			sc.SetBaseURL(jinaServer.URL + "/")
			offlineScrapeFallbacks(t, sc)

			fixture := fmt.Sprintf("---\nattempts: %d\n---\nhttps://example.com/a\n", tt.initialAttempts)
			writeInboxFile(t, tmpDir, "a.md", fixture)

			ctx := context.Background()
			processInbox(ctx, sc, en, db, v)

			inboxPath := filepath.Join(tmpDir, "inbox", "a.md")
			if _, err := os.Stat(inboxPath); !os.IsNotExist(err) {
				t.Fatalf("expected inbox/a.md to be parked on its very next failure, stat err=%v", err)
			}

			failedPath := filepath.Join(tmpDir, "inbox", "failed", "a.md")
			content, err := os.ReadFile(failedPath)
			if err != nil {
				t.Fatalf("expected inbox/failed/a.md to exist: %v", err)
			}
			wantLine := fmt.Sprintf("attempts: %d", tt.wantAttempts)
			assertContains(t, string(content), wantLine)
		})
	}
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
	offlineScrapeFallbacks(t, sc)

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

// TestIssue115_NonScrapeErrorDoesNotCountAttempt pins spec §3.3: only a
// scraper.ErrScrapeFailed error counts as a scrape attempt. A good scrape
// followed by some other failure later in processInboxItem (here, WriteRaw
// failing because raw/ is read-only) must not call inbox.RecordFailure — the
// inbox item is left byte-for-byte unchanged, with no attempts key at all.
func TestIssue115_NonScrapeErrorDoesNotCountAttempt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses the permission check this test relies on")
	}

	tmpDir, db, v, sc, en := setupTestEnv(t)

	rawDir := filepath.Join(tmpDir, "raw")
	if err := os.Chmod(rawDir, 0o555); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(rawDir, 0o755) })

	const original = "https://example.com/a\n"
	writeInboxFile(t, tmpDir, "a.md", original)

	ctx := context.Background()
	processInbox(ctx, sc, en, db, v)

	inboxPath := filepath.Join(tmpDir, "inbox", "a.md")
	content, err := os.ReadFile(inboxPath)
	if err != nil {
		t.Fatalf("expected inbox/a.md to survive a non-scrape error: %v", err)
	}
	if string(content) != original {
		t.Errorf("expected inbox/a.md to be byte-for-byte unchanged (a WriteRaw failure is not a scrape failure), got %q", content)
	}
	assertNotContains(t, string(content), "attempts:")

	if _, err := os.Stat(filepath.Join(tmpDir, "wiki", "a.md")); !os.IsNotExist(err) {
		t.Error("expected no wiki page to be written")
	}
	processed, err := db.IsProcessedByURL(vault.NormalizeURL("https://example.com/a"))
	if err != nil {
		t.Fatalf("IsProcessedByURL: %v", err)
	}
	if processed {
		t.Error("expected URL to not be marked processed")
	}
}

// TestIssue115_MoveToFailedErrorDoesNotStopCycle pins cmd/main.go's moveErr
// branch (the `attempts >= inbox.MaxAttempts` case in processInbox's switch):
// when inbox/failed can't be created (blocked here by a plain file sitting
// at that path), the item stays in inbox/ with its attempts count bumped to
// MaxAttempts, the failure is logged, and the cycle is not fatal — a second,
// good item in the same cycle is still processed.
func TestIssue115_MoveToFailedErrorDoesNotStopCycle(t *testing.T) {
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
	offlineScrapeFallbacks(t, sc)

	inboxDir := filepath.Join(tmpDir, "inbox")
	// A plain file sitting where inbox/failed needs to be created makes
	// MoveToFailed's MkdirAll fail.
	if err := os.WriteFile(filepath.Join(inboxDir, "failed"), []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	fixture := "---\nattempts: 4\n---\nhttps://example.com/fail\n"
	writeInboxFile(t, tmpDir, "fail.md", fixture)
	writeInboxFile(t, tmpDir, "ok.md", "https://example.com/ok\n")

	ctx := context.Background()
	processInbox(ctx, sc, en, db, v)

	failPath := filepath.Join(inboxDir, "fail.md")
	content, err := os.ReadFile(failPath)
	if err != nil {
		t.Fatalf("expected inbox/fail.md to stay in inbox/ when MoveToFailed fails: %v", err)
	}
	assertContains(t, string(content), "attempts: 5")

	// inbox/failed is itself a plain file here, so stat-ing a path below it
	// fails with "not a directory", not IsNotExist — either way, no moved
	// file exists there.
	if _, err := os.Stat(filepath.Join(inboxDir, "failed", "fail.md")); err == nil {
		t.Error("expected inbox/failed/fail.md to not exist since the move failed")
	}

	if _, err := os.Stat(filepath.Join(inboxDir, "ok.md")); !os.IsNotExist(err) {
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

// TestIssue115_RecordFailureErrorDoesNotStopCycle pins cmd/main.go's recErr
// branch in processInbox's switch: when inbox.RecordFailure itself can't
// write back the inbox file (here, inbox/ is read-only so its atomic
// temp-file-plus-rename write fails), the error is logged, the item is left
// byte-for-byte unchanged, and the cycle still terminates instead of hanging.
//
// Deliberately a single-item test: a second, successfully-processed item
// would also fail inbox.Delete under a read-only inbox/ (a *different*,
// pre-existing code path from the one under test here), and since a
// successful item is never added to processInbox's failedPaths skip set,
// that failed Delete makes ScanNext return the very same item forever,
// looping processInbox indefinitely. That is a real, separately-reportable
// behavior, not something to add production code to fix as a side effect of
// this test; TestIssue115_MoveToFailedErrorDoesNotStopCycle above already
// covers "a second good item is still processed" for the moveErr branch
// without hitting it, by leaving inbox/ itself writable.
func TestIssue115_RecordFailureErrorDoesNotStopCycle(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses the permission check this test relies on")
	}

	tmpDir, db, v, _, en := setupTestEnv(t)

	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(jinaServer.Close)
	sc := scraper.New()
	sc.SetBaseURL(jinaServer.URL + "/")
	offlineScrapeFallbacks(t, sc)

	const original = "https://example.com/fail\n"
	writeInboxFile(t, tmpDir, "fail.md", original)

	inboxDir := filepath.Join(tmpDir, "inbox")
	if err := os.Chmod(inboxDir, 0o555); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(inboxDir, 0o755) })

	ctx := context.Background()
	processInbox(ctx, sc, en, db, v)

	failPath := filepath.Join(inboxDir, "fail.md")
	content, err := os.ReadFile(failPath)
	if err != nil {
		t.Fatalf("expected inbox/fail.md to survive: %v", err)
	}
	if string(content) != original {
		t.Errorf("expected inbox/fail.md to be byte-for-byte unchanged when RecordFailure's write fails, got %q", content)
	}
}
