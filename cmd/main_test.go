package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"lucidvault/internal/enrich"
	"lucidvault/internal/mcpserver"
	"lucidvault/internal/scraper"
	"lucidvault/internal/store"
	"lucidvault/internal/vault"
)

// validWikiResponse returns a minimal response that passes validateResponse.
const validWikiResponse = `---
title: "Test Article"
source: "http://example.com/test"
date_saved: 2024-01-01
tags:
  - test
type: bookmark
---

# Test Article

## Summary
This is a test summary.

## Key Takeaways
- Test takeaway
`

// scrapedContentFixture is a stand-in Jina scrape result, padded past the
// content check's 200-char minimum (ADR-032) so tests exercise the normal
// scrape-succeeded path rather than the junk-content rule.
const scrapedContentFixture = "# Scraped Content\n\n" +
	"Some content here, long enough to clear the minimum content length " +
	"check used to detect stub-like scrape results in production. It pads " +
	"the body with a second sentence so the collapsed-whitespace length " +
	"comfortably clears the two-hundred character minimum on its own."

// offlineScrapeFallbacks makes the scraper's non-Jina chain steps (GitHub
// README, direct fetch, Wayback; ADR-033) fail locally, so a test's Jina stub
// alone decides the scrape outcome and nothing reaches the real network.
func offlineScrapeFallbacks(t *testing.T, sc *scraper.Scraper) {
	t.Helper()
	notFound := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(notFound.Close)
	sc.SetGitHubBaseURL(notFound.URL)
	sc.SetWaybackBaseURL(notFound.URL)
	sc.SetDirectClient(&http.Client{Transport: failingTransport{}})
}

// failingTransport is an http.RoundTripper that fails every request without
// touching the network.
type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("direct fetch disabled in test")
}

func setupTestEnv(t *testing.T) (string, *store.Store, *vault.Vault, *scraper.Scraper, *enrich.Client) {
	t.Helper()

	tmpDir := t.TempDir()

	// Vault
	v := vault.New(tmpDir)
	if err := v.Init(); err != nil {
		t.Fatalf("vault init: %v", err)
	}

	// SQLite store
	dbPath := filepath.Join(tmpDir, ".lucidvault.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("store init: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	// Test HTTP server for Jina scraper. Padded past the content-check's
	// 200-char minimum (ADR-032) so a real scrape succeeds here.
	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte(scrapedContentFixture)); err != nil {
			t.Errorf("w.Write: %v", err)
		}
	}))
	t.Cleanup(jinaServer.Close)

	sc := scraper.New()
	sc.SetBaseURL(jinaServer.URL + "/")
	offlineScrapeFallbacks(t, sc)

	// Test HTTP server for the Enrichment Backend (OpenAI-compatible)
	enrichServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeChatCompletion(t, w, validWikiResponse)
	}))
	t.Cleanup(enrichServer.Close)

	en := enrich.NewClient("test-key", "test-model", 0, 0)
	en.SetBaseURL(enrichServer.URL)

	return tmpDir, db, v, sc, en
}

// writeInboxFile creates a .md file in the inbox directory.
func writeInboxFile(t *testing.T, vaultPath, filename, content string) {
	t.Helper()
	inboxDir := filepath.Join(vaultPath, "inbox")
	if err := os.WriteFile(filepath.Join(inboxDir, filename), []byte(content), 0o644); err != nil {
		t.Fatalf("writing inbox file: %v", err)
	}
}

func TestProcessInbox_ProcessesItems(t *testing.T) {
	tmpDir, db, v, sc, en := setupTestEnv(t)

	writeInboxFile(t, tmpDir, "article-one.md", "https://example.com/1\n")
	writeInboxFile(t, tmpDir, "article-two.md", "https://example.com/2\n")

	ctx := context.Background()
	processInbox(ctx, sc, en, db, v)

	// Verify both URLs are in DB
	for _, url := range []string{"https://example.com/1", "https://example.com/2"} {
		exists, err := db.IsProcessedByURL(vault.NormalizeURL(url))
		if err != nil {
			t.Fatalf("checking url %s: %v", url, err)
		}
		if !exists {
			t.Errorf("expected URL %s to be processed", url)
		}
	}

	// Verify inbox files are deleted
	entries, _ := os.ReadDir(filepath.Join(tmpDir, "inbox"))
	if len(entries) != 0 {
		t.Errorf("expected inbox to be empty, got %d files", len(entries))
	}

	// Verify wiki files exist
	if _, err := os.Stat(filepath.Join(tmpDir, "wiki", "article-one.md")); os.IsNotExist(err) {
		t.Error("expected wiki file article-one.md to exist")
	}
	if _, err := os.Stat(filepath.Join(tmpDir, "wiki", "article-two.md")); os.IsNotExist(err) {
		t.Error("expected wiki file article-two.md to exist")
	}

	// Verify raw files exist (without date prefix)
	if _, err := os.Stat(filepath.Join(tmpDir, "raw", "article-one.md")); os.IsNotExist(err) {
		t.Error("expected raw file article-one.md to exist")
	}
}

func TestProcessInbox_WithFrontmatter(t *testing.T) {
	tmpDir, db, v, sc, en := setupTestEnv(t)

	content := `---
title: "My Custom Title"
tags:
  - golang
  - testing
---
https://example.com/custom
`
	writeInboxFile(t, tmpDir, "custom.md", content)

	ctx := context.Background()
	processInbox(ctx, sc, en, db, v)

	// Verify it was processed
	exists, err := db.IsProcessedByURL(vault.NormalizeURL("https://example.com/custom"))
	if err != nil {
		t.Fatalf("checking url: %v", err)
	}
	if !exists {
		t.Error("expected custom URL to be processed")
	}

	// Verify inbox file deleted
	entries, _ := os.ReadDir(filepath.Join(tmpDir, "inbox"))
	if len(entries) != 0 {
		t.Errorf("expected inbox to be empty, got %d files", len(entries))
	}
}

func TestProcessInbox_FailedItemKeepsFile(t *testing.T) {
	tmpDir, db, v, sc, en := setupTestEnv(t)

	writeInboxFile(t, tmpDir, "will-fail.md", "https://example.com/fail\n")

	// Sabotage wiki write by creating a directory where the file should go
	wikiDir := filepath.Join(tmpDir, "wiki", "will-fail.md")
	if err := os.MkdirAll(wikiDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	ctx := context.Background()
	processInbox(ctx, sc, en, db, v)

	// Verify inbox file still exists (for retry)
	entries, _ := os.ReadDir(filepath.Join(tmpDir, "inbox"))
	if len(entries) != 1 {
		t.Errorf("expected inbox file to remain for retry, got %d files", len(entries))
	}

	// Verify URL is NOT in DB
	exists, err := db.IsProcessedByURL(vault.NormalizeURL("https://example.com/fail"))
	if err != nil {
		t.Fatalf("checking url: %v", err)
	}
	if exists {
		t.Error("expected failed URL to NOT be in DB")
	}
}

func TestProcessInbox_ReprocessingOverwrites(t *testing.T) {
	tmpDir, db, v, sc, en := setupTestEnv(t)

	// First processing
	writeInboxFile(t, tmpDir, "reprocess.md", "https://example.com/reprocess\n")

	ctx := context.Background()
	processInbox(ctx, sc, en, db, v)

	// Verify processed
	exists, err := db.IsProcessedByURL(vault.NormalizeURL("https://example.com/reprocess"))
	if err != nil {
		t.Fatalf("checking url: %v", err)
	}
	if !exists {
		t.Fatal("expected URL to be processed after first run")
	}

	// Drop the same URL again (user wants reprocessing)
	writeInboxFile(t, tmpDir, "reprocess.md", "https://example.com/reprocess\n")

	processInbox(ctx, sc, en, db, v)

	// Verify still processed and inbox file deleted
	exists, err = db.IsProcessedByURL(vault.NormalizeURL("https://example.com/reprocess"))
	if err != nil {
		t.Fatalf("checking url after reprocess: %v", err)
	}
	if !exists {
		t.Error("expected URL to still be in DB after reprocessing")
	}

	entries, _ := os.ReadDir(filepath.Join(tmpDir, "inbox"))
	if len(entries) != 0 {
		t.Errorf("expected inbox to be empty after reprocessing, got %d files", len(entries))
	}
}

func TestProcessInbox_ShutdownStopsProcessing(t *testing.T) {
	tmpDir := t.TempDir()

	v := vault.New(tmpDir)
	if err := v.Init(); err != nil {
		t.Fatalf("vault init: %v", err)
	}

	dbPath := filepath.Join(tmpDir, ".lucidvault.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("store init: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	// Cancel context from the Ollama handler after enriching the first item.
	ctx, cancel := context.WithCancel(context.Background())
	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte(scrapedContentFixture)); err != nil {
			t.Errorf("w.Write: %v", err)
		}
	}))
	t.Cleanup(jinaServer.Close)

	sc := scraper.New()
	sc.SetBaseURL(jinaServer.URL + "/")
	offlineScrapeFallbacks(t, sc)

	var ollamaCalls atomic.Int32
	ollamaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := ollamaCalls.Add(1)
		if n > 1 {
			cancel()
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		writeChatCompletion(t, w, validWikiResponse)
	}))
	t.Cleanup(ollamaServer.Close)

	en := enrich.NewClient("test-key", "test-model", 0, 0)
	en.SetBaseURL(ollamaServer.URL)

	writeInboxFile(t, tmpDir, "article-a.md", "https://example.com/a\n")
	writeInboxFile(t, tmpDir, "article-b.md", "https://example.com/b\n")

	processInbox(ctx, sc, en, db, v)

	// First item should be processed
	exists, err := db.IsProcessedByURL(vault.NormalizeURL("https://example.com/a"))
	if err != nil {
		t.Fatalf("checking url: %v", err)
	}
	if !exists {
		t.Error("expected first URL to be processed before shutdown")
	}

	// Second item's inbox file should still exist
	inboxFiles, _ := os.ReadDir(filepath.Join(tmpDir, "inbox"))
	if len(inboxFiles) != 1 {
		t.Errorf("expected 1 inbox file remaining, got %d", len(inboxFiles))
	}
}

func TestRunPollCycle_InboxAndNotes(t *testing.T) {
	tmpDir, db, v, sc, en := setupTestEnv(t)

	// Create inbox file
	writeInboxFile(t, tmpDir, "test-article.md", "https://example.com/test\n")

	// Create note
	noteContent := `---
tags:
  - golang
---

# My Note

Some content.
`
	notePath := filepath.Join(tmpDir, "notes", "test-note.md")
	if err := os.WriteFile(notePath, []byte(noteContent), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cfg := &config{}
	ctx := context.Background()
	runPollCycle(ctx, cfg, nil, sc, en, db, v)

	// Verify bookmark processed
	exists, err := db.IsProcessedByURL(vault.NormalizeURL("https://example.com/test"))
	if err != nil {
		t.Fatalf("checking url: %v", err)
	}
	if !exists {
		t.Error("expected inbox item to be processed")
	}

	// Verify note indexed
	hash, err := db.GetNoteHash("notes/test-note.md")
	if err != nil {
		t.Fatalf("GetNoteHash: %v", err)
	}
	if hash == "" {
		t.Error("expected note to be indexed")
	}

	// Verify index has both
	indexPath := filepath.Join(tmpDir, "index.md")
	content := readFile(t, indexPath)
	assertContains(t, content, "[[test-article]]")
	assertContains(t, content, "[[test-note]]")
}

func TestReEnrichAll_UpdatesWikiContent(t *testing.T) {
	tmpDir, db, v, sc, en := setupTestEnv(t)

	// First: process an inbox item to create raw + wiki + DB record
	writeInboxFile(t, tmpDir, "enrich-test.md", "https://example.com/enrich\n")
	ctx := context.Background()
	processInbox(ctx, sc, en, db, v)

	// Verify wiki exists
	wikiPath := filepath.Join(tmpDir, "wiki", "enrich-test.md")
	if _, err := os.Stat(wikiPath); os.IsNotExist(err) {
		t.Fatal("expected wiki file to exist after initial processing")
	}

	// Re-enrich — should overwrite wiki
	reEnrichAll(ctx, en, db, v)

	// Wiki file should still exist (overwritten)
	if _, err := os.Stat(wikiPath); os.IsNotExist(err) {
		t.Error("expected wiki file to exist after re-enrichment")
	}

	// DB record should still exist
	exists, err := db.IsProcessedByURL(vault.NormalizeURL("https://example.com/enrich"))
	if err != nil {
		t.Fatalf("checking url: %v", err)
	}
	if !exists {
		t.Error("expected URL to still be in DB after re-enrichment")
	}
}

func TestReEnrichBookmark_MissingRawPath(t *testing.T) {
	_, db, v, _, _ := setupTestEnv(t)

	// Insert a bookmark with no raw path
	rec := store.BookmarkRecord{
		WikiPath:      "wiki/no-raw.md",
		RawPath:       "",
		Title:         "No Raw",
		URL:           "http://example.com/no-raw",
		URLNormalized: "http://example.com/no-raw",
	}

	ctx := context.Background()
	en := enrich.NewClient("test-key", "test-model", 0, 0)

	err := reEnrichBookmark(ctx, rec, en, db, v)
	if err == nil {
		t.Error("expected error for bookmark with empty raw path")
	}
}

func TestProcessNotes_IndexesNewNote(t *testing.T) {
	tmpDir, db, v, _, en := setupTestEnv(t)

	noteContent := `---
tags:
  - golang
  - testing
---

# My Test Note

Some content here.
`
	notePath := filepath.Join(tmpDir, "notes", "test-note.md")
	if err := os.WriteFile(notePath, []byte(noteContent), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	ctx := context.Background()
	processNotes(ctx, en, db, v)

	hash, err := db.GetNoteHash("notes/test-note.md")
	if err != nil {
		t.Fatalf("GetNoteHash: %v", err)
	}
	if hash == "" {
		t.Error("expected DB to have a hash for the note")
	}

	// Verify wiki copy was created
	wikiFile := filepath.Join(tmpDir, "wiki", "test-note.md")
	if _, err := os.Stat(wikiFile); os.IsNotExist(err) {
		t.Error("expected wiki copy to be created for note")
	}

	// Verify index.md points to wiki slug (not notes/ slug) and has tags
	indexPath := filepath.Join(tmpDir, "index.md")
	content := readFile(t, indexPath)
	assertContains(t, content, "[[test-note]]")
	assertContains(t, content, "golang")
	assertContains(t, content, "testing")
	// Should NOT point to notes/ path
	assertNotContains(t, content, "[[notes/test-note]]")
}

func TestProcessNotes_SkipsUnchanged(t *testing.T) {
	tmpDir, db, v, _, en := setupTestEnv(t)

	noteContent := `---
tags:
  - golang
---

# Unchanged Note

Content here.
`
	notePath := filepath.Join(tmpDir, "notes", "unchanged-note.md")
	if err := os.WriteFile(notePath, []byte(noteContent), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	ctx := context.Background()
	// First run
	processNotes(ctx, en, db, v)

	indexPath := filepath.Join(tmpDir, "index.md")
	contentBefore := readFile(t, indexPath)

	// Second run
	processNotes(ctx, en, db, v)

	contentAfter := readFile(t, indexPath)
	if contentBefore != contentAfter {
		t.Errorf("expected index.md to be unchanged on second run")
	}
}

func TestProcessNotes_UpdatesChangedNote(t *testing.T) {
	tmpDir, db, v, _, en := setupTestEnv(t)

	noteV1 := `---
tags:
  - golang
---

# My Note

Version one.
`
	notePath := filepath.Join(tmpDir, "notes", "changing-note.md")
	if err := os.WriteFile(notePath, []byte(noteV1), 0o644); err != nil {
		t.Fatalf("WriteFile v1: %v", err)
	}

	ctx := context.Background()
	processNotes(ctx, en, db, v)

	noteV2 := `---
tags:
  - rust
---

# My Note

Version two.
`
	if err := os.WriteFile(notePath, []byte(noteV2), 0o644); err != nil {
		t.Fatalf("WriteFile v2: %v", err)
	}

	processNotes(ctx, en, db, v)

	indexPath := filepath.Join(tmpDir, "index.md")
	content := readFile(t, indexPath)
	assertContains(t, content, "rust")
	assertNotContains(t, content, "golang")

	// Verify wiki copy was updated
	wikiFile := filepath.Join(tmpDir, "wiki", "changing-note.md")
	wikiContent := readFile(t, wikiFile)
	assertContains(t, wikiContent, "Version two")
}

func TestProcessNotes_ReconcilesDeletedNote(t *testing.T) {
	tmpDir, db, v, _, en := setupTestEnv(t)

	noteContent := `---
tags:
  - golang
---

# To Be Deleted

Some content.
`
	notePath := filepath.Join(tmpDir, "notes", "deleted-note.md")
	if err := os.WriteFile(notePath, []byte(noteContent), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	ctx := context.Background()
	processNotes(ctx, en, db, v)

	// Verify note is indexed via wiki slug
	indexPath := filepath.Join(tmpDir, "index.md")
	assertContains(t, readFile(t, indexPath), "[[deleted-note]]")

	// Verify wiki copy exists
	wikiFile := filepath.Join(tmpDir, "wiki", "deleted-note.md")
	if _, err := os.Stat(wikiFile); os.IsNotExist(err) {
		t.Fatal("expected wiki copy to exist before deletion")
	}

	// Delete the note file
	if err := os.Remove(notePath); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	processNotes(ctx, en, db, v)

	// Verify index no longer contains the note
	assertNotContains(t, readFile(t, indexPath), "[[deleted-note]]")

	// Verify wiki copy was also deleted
	if _, err := os.Stat(wikiFile); !os.IsNotExist(err) {
		t.Error("expected wiki copy to be removed after note deletion")
	}

	hash, err := db.GetNoteHash("notes/deleted-note.md")
	if err != nil {
		t.Fatalf("GetNoteHash after delete: %v", err)
	}
	if hash != "" {
		t.Errorf("expected DB hash to be empty after deletion, got %q", hash)
	}
}

func TestProcessNotes_RecursiveSubdirectories(t *testing.T) {
	tmpDir, db, v, _, en := setupTestEnv(t)

	subDir := filepath.Join(tmpDir, "notes", "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	noteContent := `---
tags:
  - deep
---

# Deep Note

Nested content.
`
	notePath := filepath.Join(subDir, "deep-note.md")
	if err := os.WriteFile(notePath, []byte(noteContent), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	ctx := context.Background()
	processNotes(ctx, en, db, v)

	// Wiki copy uses the base filename as slug
	indexPath := filepath.Join(tmpDir, "index.md")
	assertContains(t, readFile(t, indexPath), "[[deep-note]]")

	// Verify wiki copy exists
	wikiFile := filepath.Join(tmpDir, "wiki", "deep-note.md")
	if _, err := os.Stat(wikiFile); os.IsNotExist(err) {
		t.Error("expected wiki copy for nested note")
	}

	// Verify DB has the note
	hash, err := db.GetNoteHash("notes/sub/deep-note.md")
	if err != nil {
		t.Fatalf("GetNoteHash: %v", err)
	}
	if hash == "" {
		t.Error("expected DB to have a hash for the nested note")
	}
}

func TestProcessNotes_AutoTagsTaglessNote(t *testing.T) {
	tmpDir := t.TempDir()

	v := vault.New(tmpDir)
	if err := v.Init(); err != nil {
		t.Fatalf("vault init: %v", err)
	}

	dbPath := filepath.Join(tmpDir, ".lucidvault.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("store init: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	// Mock Ollama server that returns tags for SuggestTags
	ollamaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeChatCompletion(t, w, "golang, concurrency, goroutines")
	}))
	t.Cleanup(ollamaServer.Close)

	en := enrich.NewClient("test-key", "test-model", 0, 0)
	en.SetBaseURL(ollamaServer.URL)

	// Note WITHOUT tags
	noteContent := "# Go Concurrency\n\nGoroutines and channels are great."
	notePath := filepath.Join(tmpDir, "notes", "go-concurrency.md")
	if err := os.WriteFile(notePath, []byte(noteContent), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	ctx := context.Background()
	processNotes(ctx, en, db, v)

	// Verify wiki copy was created with auto-tags in frontmatter
	wikiFile := filepath.Join(tmpDir, "wiki", "go-concurrency.md")
	wikiContent := readFile(t, wikiFile)
	assertContains(t, wikiContent, "tags:")
	assertContains(t, wikiContent, "golang")
	assertContains(t, wikiContent, "type: note")

	// Verify index has auto-tags
	indexPath := filepath.Join(tmpDir, "index.md")
	indexContent := readFile(t, indexPath)
	assertContains(t, indexContent, "[[go-concurrency]]")
	assertContains(t, indexContent, "golang")
}

func TestSyncEdgesFromContent_CreatesEdges(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, ".lucidvault.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("store init: %v", err)
	}
	defer func() { _ = db.Close() }()

	content := "See also [[page-b]] and [[page-c]] for details."
	syncEdgesFromContent(db, "page-a", content)

	out, err := db.GetOutboundEdges("page-a")
	if err != nil {
		t.Fatalf("GetOutboundEdges: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("expected 2 outbound edges, got %d", len(out))
	}

	slugs := map[string]bool{}
	for _, e := range out {
		slugs[e.ToSlug] = true
		if e.Type != "wikilink" {
			t.Errorf("expected edge type 'wikilink', got %q", e.Type)
		}
	}
	if !slugs["page-b"] || !slugs["page-c"] {
		t.Errorf("expected edges to page-b and page-c, got %v", slugs)
	}
}

func TestSyncEdgesFromContent_ReplacesOnUpdate(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, ".lucidvault.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("store init: %v", err)
	}
	defer func() { _ = db.Close() }()

	// First version links to page-b
	syncEdgesFromContent(db, "page-a", "Link to [[page-b]].")

	// Updated version links to page-c instead
	syncEdgesFromContent(db, "page-a", "Link to [[page-c]].")

	out, err := db.GetOutboundEdges("page-a")
	if err != nil {
		t.Fatalf("GetOutboundEdges: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("expected 1 outbound edge after update, got %d", len(out))
	}
	if out[0].ToSlug != "page-c" {
		t.Errorf("expected edge to page-c, got %q", out[0].ToSlug)
	}
}

func TestRebuildAllEdges_ScansWikiDir(t *testing.T) {
	tmpDir := t.TempDir()

	v := vault.New(tmpDir)
	if err := v.Init(); err != nil {
		t.Fatalf("vault init: %v", err)
	}

	dbPath := filepath.Join(tmpDir, ".lucidvault.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("store init: %v", err)
	}
	defer func() { _ = db.Close() }()

	// Create wiki files with wikilinks
	wikiDir := filepath.Join(tmpDir, "wiki")
	if err := os.WriteFile(filepath.Join(wikiDir, "page-a.md"), []byte("Links to [[page-b]] and [[page-c]]."), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wikiDir, "page-b.md"), []byte("Links back to [[page-a]]."), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := rebuildAllEdges(db, v); err != nil {
		t.Fatalf("rebuildAllEdges: %v", err)
	}

	count, err := db.EdgeCount()
	if err != nil {
		t.Fatalf("EdgeCount: %v", err)
	}
	if count != 3 {
		t.Errorf("expected 3 edges (a->b, a->c, b->a), got %d", count)
	}

	// Verify specific edges
	outA, err := db.GetOutboundEdges("page-a")
	if err != nil {
		t.Fatalf("GetOutboundEdges page-a: %v", err)
	}
	if len(outA) != 2 {
		t.Errorf("expected 2 outbound from page-a, got %d", len(outA))
	}

	outB, err := db.GetOutboundEdges("page-b")
	if err != nil {
		t.Fatalf("GetOutboundEdges page-b: %v", err)
	}
	if len(outB) != 1 || outB[0].ToSlug != "page-a" {
		t.Errorf("expected page-b -> [page-a], got %v", outB)
	}
}

func TestProcessInbox_SyncsEdges(t *testing.T) {
	tmpDir := t.TempDir()

	v := vault.New(tmpDir)
	if err := v.Init(); err != nil {
		t.Fatalf("vault init: %v", err)
	}

	dbPath := filepath.Join(tmpDir, ".lucidvault.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("store init: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(scrapedContentFixture))
	}))
	t.Cleanup(jinaServer.Close)

	sc := scraper.New()
	sc.SetBaseURL(jinaServer.URL + "/")
	offlineScrapeFallbacks(t, sc)

	// Enricher returns content WITH wikilinks
	wikiWithLinks := `---
title: "Test Article"
source: "http://example.com/test"
date_saved: 2024-01-01
tags:
  - test
type: bookmark
---

# Test Article

## Summary
See also [[related-topic]] and [[another-page]].

## Key Takeaways
- Test takeaway
`
	ollamaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeChatCompletion(t, w, wikiWithLinks)
	}))
	t.Cleanup(ollamaServer.Close)

	en := enrich.NewClient("test-key", "test-model", 0, 0)
	en.SetBaseURL(ollamaServer.URL)

	writeInboxFile(t, tmpDir, "test-article.md", "https://example.com/test\n")

	ctx := context.Background()
	processInbox(ctx, sc, en, db, v)

	// Verify edges were created
	out, err := db.GetOutboundEdges("test-article")
	if err != nil {
		t.Fatalf("GetOutboundEdges: %v", err)
	}
	if len(out) != 2 {
		t.Errorf("expected 2 outbound edges from test-article, got %d: %v", len(out), out)
	}
}

// TestIssue96_ReEnrichPreservesRelatedAndSyncsEdges: re-enriching a bookmark
// must keep the auto-linked ## Related lines other pages added to it, re-sync
// its outbound edges to the new file content, and run auto-linking with the
// new tags (ADR-018, ADR-020).
func TestIssue96_ReEnrichPreservesRelatedAndSyncsEdges(t *testing.T) {
	const (
		urlA = "https://example.com/alpha-article"
		urlB = "https://example.com/beta-article"
	)

	wikiPage := func(title, url, body string) string {
		return "---\ntitle: \"" + title + "\"\nsource: \"" + url + "\"\ndate_saved: 2024-01-01\n" +
			"tags:\n  - golang\n  - testing\ntype: bookmark\n---\n\n# " + title + "\n\n" +
			"## Summary\n" + body + "\n\n## Key Takeaways\n- Takeaway\n"
	}

	// setup processes bookmarks A then B through the inbox, so B's auto-link
	// pass appends "- [[b]] — shared tags: golang, testing" to page A. After
	// setup the enricher answers every request with reEnriched.
	setup := func(t *testing.T, reEnriched string) (string, *store.Store, *vault.Vault, *enrich.Client) {
		t.Helper()
		tmpDir := t.TempDir()

		v := vault.New(tmpDir)
		if err := v.Init(); err != nil {
			t.Fatalf("vault init: %v", err)
		}
		db, err := store.New(filepath.Join(tmpDir, ".lucidvault.db"))
		if err != nil {
			t.Fatalf("store init: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })

		jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(scrapedContentFixture))
		}))
		t.Cleanup(jinaServer.Close)
		sc := scraper.New()
		sc.SetBaseURL(jinaServer.URL + "/")
		offlineScrapeFallbacks(t, sc)

		var reEnrichPhase atomic.Bool
		enrichServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqBody, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("reading enrich request: %v", err)
			}
			switch {
			case reEnrichPhase.Load():
				writeChatCompletion(t, w, reEnriched)
			case strings.Contains(string(reqBody), urlA):
				writeChatCompletion(t, w, wikiPage("A", urlA, "Original A links to [[old-link]]."))
			default:
				writeChatCompletion(t, w, wikiPage("B", urlB, "Original B content."))
			}
		}))
		t.Cleanup(enrichServer.Close)
		en := enrich.NewClient("test-key", "test-model", 0, 0)
		en.SetBaseURL(enrichServer.URL)

		writeInboxFile(t, tmpDir, "a.md", "---\ntitle: A\n---\n"+urlA+"\n")
		writeInboxFile(t, tmpDir, "b.md", "---\ntitle: B\n---\n"+urlB+"\n")
		processInbox(context.Background(), sc, en, db, v)

		// Fixture sanity: page A carries the auto-linked backlink to B, and
		// its edges include both its own link and the backlink.
		pageA := readFile(t, filepath.Join(tmpDir, "wiki", "a.md"))
		if !strings.Contains(pageA, "[[b]] — shared tags:") {
			t.Fatalf("fixture: expected page a to have an auto-linked [[b]] line, got:\n%s", pageA)
		}
		assertOutboundEdges(t, db, "a", []string{"b", "old-link"})

		reEnrichPhase.Store(true)
		return tmpDir, db, v, en
	}

	bookmarkByURL := func(t *testing.T, db *store.Store, url string) store.BookmarkRecord {
		t.Helper()
		recs, err := db.ListBookmarks()
		if err != nil {
			t.Fatalf("ListBookmarks: %v", err)
		}
		for _, rec := range recs {
			if rec.URL == url {
				return rec
			}
		}
		t.Fatalf("no bookmark record for %s", url)
		return store.BookmarkRecord{}
	}

	t.Run("same slug", func(t *testing.T) {
		tmpDir, db, v, en := setup(t, wikiPage("A", urlA, "Re-enriched A links to [[c]]."))
		rec := bookmarkByURL(t, db, urlA)

		if err := reEnrichBookmark(context.Background(), rec, en, db, v); err != nil {
			t.Fatalf("reEnrichBookmark: %v", err)
		}

		pageA := readFile(t, filepath.Join(tmpDir, "wiki", "a.md"))
		assertContains(t, pageA, "[[c]]")
		assertContains(t, pageA, "[[b]] — shared tags:")
		assertNotContains(t, pageA, "[[old-link]]")

		assertOutboundEdges(t, db, "a", mcpserver.ParseWikiLinks(pageA))
		assertOutboundEdges(t, db, "a", []string{"b", "c"})

		pageB := readFile(t, filepath.Join(tmpDir, "wiki", "b.md"))
		assertContains(t, pageB, "[[a]] — shared tags:")
	})

	t.Run("slug change", func(t *testing.T) {
		tmpDir, db, v, en := setup(t, wikiPage("A2", urlA, "Re-enriched A2 links to [[c]]."))
		rec := bookmarkByURL(t, db, urlA)
		rec.Title = "A2"

		if err := reEnrichBookmark(context.Background(), rec, en, db, v); err != nil {
			t.Fatalf("reEnrichBookmark: %v", err)
		}

		assertOutboundEdges(t, db, "a", nil)

		pageA2 := readFile(t, filepath.Join(tmpDir, "wiki", "a2.md"))
		assertContains(t, pageA2, "[[b]] — shared tags:")
		assertOutboundEdges(t, db, "a2", mcpserver.ParseWikiLinks(pageA2))
		assertOutboundEdges(t, db, "a2", []string{"b", "c"})

		// Old slug's wiki file must be gone, not left behind as a stale dupe.
		if _, err := os.Stat(filepath.Join(tmpDir, "wiki", "a.md")); !os.IsNotExist(err) {
			t.Errorf("expected wiki/a.md to be deleted after slug change, stat err = %v", err)
		}

		// Index must drop the old slug and carry the new one (see
		// TestRunPollCycle_InboxAndNotes for this same index.md pattern).
		indexContent := readFile(t, filepath.Join(tmpDir, "index.md"))
		assertNotContains(t, indexContent, "[[a]]")
		assertContains(t, indexContent, "[[a2]]")

		// Auto-linking must re-run with the new slug: page b's backlink
		// should now point at a2, mirroring the "same slug" subtest's check
		// of page b's [[a]] line.
		pageB := readFile(t, filepath.Join(tmpDir, "wiki", "b.md"))
		assertContains(t, pageB, "[[a2]] — shared tags:")
	})
}

// TestIssue96_InboxReprocessPreservesRelated: dropping a URL into the inbox
// a second time (the inbox-side counterpart to re-enrich) must also carry
// over the auto-linked ## Related lines other pages already added, via
// processInboxItem's own call to carryOverRelatedLines, gated to the
// same-URL-reprocess case, and must re-sync outbound edges from the merged
// content.
func TestIssue96_InboxReprocessPreservesRelated(t *testing.T) {
	const (
		urlA = "https://example.com/inbox-alpha"
		urlB = "https://example.com/inbox-beta"
	)

	wikiPage := func(title, url, body string) string {
		return "---\ntitle: \"" + title + "\"\nsource: \"" + url + "\"\ndate_saved: 2024-01-01\n" +
			"tags:\n  - golang\n  - testing\ntype: bookmark\n---\n\n# " + title + "\n\n" +
			"## Summary\n" + body + "\n\n## Key Takeaways\n- Takeaway\n"
	}

	tmpDir := t.TempDir()
	v := vault.New(tmpDir)
	if err := v.Init(); err != nil {
		t.Fatalf("vault init: %v", err)
	}
	db, err := store.New(filepath.Join(tmpDir, ".lucidvault.db"))
	if err != nil {
		t.Fatalf("store init: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(scrapedContentFixture))
	}))
	t.Cleanup(jinaServer.Close)
	sc := scraper.New()
	sc.SetBaseURL(jinaServer.URL + "/")
	offlineScrapeFallbacks(t, sc)

	// reprocessPhase flips once A has been dropped into the inbox a second
	// time, so the enrich backend returns different content for A's
	// reprocessing — content that, like the first pass, has no ## Related
	// section of its own (that section only ever comes from auto-linking).
	var reprocessPhase atomic.Bool
	enrichServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqBody, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading enrich request: %v", err)
		}
		switch {
		case reprocessPhase.Load():
			writeChatCompletion(t, w, wikiPage("A", urlA, "Reprocessed A with brand new content."))
		case strings.Contains(string(reqBody), urlA):
			writeChatCompletion(t, w, wikiPage("A", urlA, "Original A content."))
		default:
			writeChatCompletion(t, w, wikiPage("B", urlB, "Original B content."))
		}
	}))
	t.Cleanup(enrichServer.Close)
	en := enrich.NewClient("test-key", "test-model", 0, 0)
	en.SetBaseURL(enrichServer.URL)

	// Process A then B so B's auto-link pass appends a backlink to A.
	writeInboxFile(t, tmpDir, "a.md", "---\ntitle: A\n---\n"+urlA+"\n")
	writeInboxFile(t, tmpDir, "b.md", "---\ntitle: B\n---\n"+urlB+"\n")
	processInbox(context.Background(), sc, en, db, v)

	pageA := readFile(t, filepath.Join(tmpDir, "wiki", "a.md"))
	if !strings.Contains(pageA, "[[b]] — shared tags:") {
		t.Fatalf("fixture: expected page a to have an auto-linked [[b]] line, got:\n%s", pageA)
	}

	// Drop A's URL into the inbox again (see TestProcessInbox_ReprocessingOverwrites
	// for this same re-drop pattern) so processInboxItem runs a second time
	// for slug "a", this time with enrich output carrying no Related section.
	reprocessPhase.Store(true)
	writeInboxFile(t, tmpDir, "a.md", "---\ntitle: A\n---\n"+urlA+"\n")
	processInbox(context.Background(), sc, en, db, v)

	pageA = readFile(t, filepath.Join(tmpDir, "wiki", "a.md"))
	assertContains(t, pageA, "Reprocessed A with brand new content")
	assertContains(t, pageA, "[[b]] — shared tags:")

	// Confirms syncEdgesFromContent ran on the merged/final content, not the
	// raw pre-merge enrich output.
	assertOutboundEdges(t, db, "a", mcpserver.ParseWikiLinks(pageA))
	assertOutboundEdges(t, db, "a", []string{"b"})
}

// TestIssue96_InboxSlugCollisionDoesNotCarryOver pins the pre-#96 behavior
// for a slug collision between two DIFFERENT, unrelated URLs: processing one
// bookmark must not carry over the other's auto-linked ## Related lines.
// Slug ownership between unrelated pages is the subject of a separate open
// issue (#102, needs-decision); this test only guards against this PR's
// same-URL carry-over gate (cmd/main.go, processInboxItem's sameURLReprocess
// check) silently regressing to fire on any slug collision.
func TestIssue96_InboxSlugCollisionDoesNotCarryOver(t *testing.T) {
	const (
		urlFirst  = "https://example.com/collision-first"
		urlSecond = "https://example.com/collision-second"
	)

	wikiPage := func(title, url, body string) string {
		return "---\ntitle: \"" + title + "\"\nsource: \"" + url + "\"\ndate_saved: 2024-01-01\n" +
			"tags:\n  - golang\n  - testing\ntype: bookmark\n---\n\n# " + title + "\n\n" +
			"## Summary\n" + body + "\n\n## Key Takeaways\n- Takeaway\n"
	}

	tmpDir, db, v, sc, _ := setupTestEnv(t)

	var secondPhase atomic.Bool
	enrichServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqBody, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading enrich request: %v", err)
		}
		switch {
		case secondPhase.Load():
			writeChatCompletion(t, w, wikiPage("Collision", urlSecond, "Second URL, unrelated content."))
		case strings.Contains(string(reqBody), urlFirst):
			writeChatCompletion(t, w, wikiPage("Collision", urlFirst, "First URL original content."))
		default:
			writeChatCompletion(t, w, wikiPage("Other", "https://example.com/other", "Other page content."))
		}
	}))
	t.Cleanup(enrichServer.Close)
	en := enrich.NewClient("test-key", "test-model", 0, 0)
	en.SetBaseURL(enrichServer.URL)

	// Process an unrelated "other" bookmark and the first "collision" bookmark
	// so the other page auto-links a backlink onto the collision slug's page.
	writeInboxFile(t, tmpDir, "other.md", "---\ntitle: Other\n---\nhttps://example.com/other\n")
	writeInboxFile(t, tmpDir, "first.md", "---\ntitle: Collision\n---\n"+urlFirst+"\n")
	processInbox(context.Background(), sc, en, db, v)

	pageFirst := readFile(t, filepath.Join(tmpDir, "wiki", "collision.md"))
	if !strings.Contains(pageFirst, "[[other]] — shared tags:") {
		t.Fatalf("fixture: expected page collision to have an auto-linked [[other]] line, got:\n%s", pageFirst)
	}

	// A second, DIFFERENT URL whose title generates the same slug
	// ("collision") now gets processed for the first time (it is not the
	// same bookmark being reprocessed).
	secondPhase.Store(true)
	writeInboxFile(t, tmpDir, "second.md", "---\ntitle: Collision\n---\n"+urlSecond+"\n")
	processInbox(context.Background(), sc, en, db, v)

	pageSecond := readFile(t, filepath.Join(tmpDir, "wiki", "collision.md"))
	assertContains(t, pageSecond, "Second URL, unrelated content")
	// The unrelated page's auto-linked Related line must NOT carry over onto
	// the colliding second URL's page — that would be a production change to
	// #102's unresolved case, which this PR must not make.
	assertNotContains(t, pageSecond, "[[other]] — shared tags:")
}

// assertOutboundEdges checks that slug's outbound edges point at exactly the
// want slugs, in any order.
func assertOutboundEdges(t *testing.T, db *store.Store, slug string, want []string) {
	t.Helper()
	edges, err := db.GetOutboundEdges(slug)
	if err != nil {
		t.Fatalf("GetOutboundEdges(%q): %v", slug, err)
	}
	got := make([]string, 0, len(edges))
	for _, e := range edges {
		got = append(got, e.ToSlug)
	}
	wantSorted := append([]string{}, want...)
	sort.Strings(got)
	sort.Strings(wantSorted)
	if strings.Join(got, ",") != strings.Join(wantSorted, ",") {
		t.Errorf("outbound edges of %q = %v, want %v", slug, got, wantSorted)
	}
}
