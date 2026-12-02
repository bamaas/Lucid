package mcpserver

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lucidvault/internal/store"
	"lucidvault/internal/vault"
)

// setupWriteTestVault creates a temporary vault with a wiki page and store.
func setupWriteTestVault(t *testing.T) (*vault.Vault, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"wiki", "raw", "notes"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatalf("creating %s dir: %v", sub, err)
		}
	}

	dbPath := filepath.Join(dir, "test.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("creating store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	v := vault.New(dir)
	return v, db, dir
}

// ---------------------------------------------------------------------------
// HandleUpdateWiki
// ---------------------------------------------------------------------------

const wikiPageWithSections = `---
title: "Test Page"
source: "https://example.com/test"
date_saved: 2024-01-15
tags:
  - test
type: bookmark
---

# Test Page

## Summary
Original summary content.

## Key Takeaways
- Point one
- Point two

## Related
- [[other-page]] — Other page
`

func TestHandleUpdateWiki_ReplacesSection(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	if err := os.WriteFile(filepath.Join(dir, "wiki/test-page.md"), []byte(wikiPageWithSections), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}

	err := HandleUpdateWiki(v, db, "test-page", "Summary", "New summary content.\nWith multiple lines.")
	if err != nil {
		t.Fatalf("HandleUpdateWiki: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(dir, "wiki/test-page.md"))
	if err != nil {
		t.Fatalf("reading wiki page: %v", err)
	}
	s := string(content)

	// New content should be present.
	if !strings.Contains(s, "New summary content.") {
		t.Errorf("expected new summary content, got:\n%s", s)
	}
	// Old content should be gone.
	if strings.Contains(s, "Original summary content.") {
		t.Errorf("old summary content should be replaced, got:\n%s", s)
	}
	// Other sections should be preserved.
	if !strings.Contains(s, "## Key Takeaways") {
		t.Errorf("Key Takeaways section should be preserved, got:\n%s", s)
	}
	if !strings.Contains(s, "- Point one") {
		t.Errorf("Key Takeaways content should be preserved, got:\n%s", s)
	}
}

func TestHandleUpdateWiki_SectionAtEOF(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	if err := os.WriteFile(filepath.Join(dir, "wiki/test-page.md"), []byte(wikiPageWithSections), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}

	err := HandleUpdateWiki(v, db, "test-page", "Related", "- [[new-link]] — New link")
	if err != nil {
		t.Fatalf("HandleUpdateWiki: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(dir, "wiki/test-page.md"))
	if err != nil {
		t.Fatalf("reading wiki page: %v", err)
	}
	s := string(content)

	if !strings.Contains(s, "- [[new-link]] — New link") {
		t.Errorf("expected new Related content, got:\n%s", s)
	}
	if strings.Contains(s, "- [[other-page]]") {
		t.Errorf("old Related content should be replaced, got:\n%s", s)
	}
}

func TestHandleUpdateWiki_EmptySection(t *testing.T) {
	page := `---
title: "Empty Section Test"
tags: []
---

# Empty Section Test

## Summary

## Key Takeaways
- Something
`
	v, db, dir := setupWriteTestVault(t)
	if err := os.WriteFile(filepath.Join(dir, "wiki/empty-section.md"), []byte(page), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}

	err := HandleUpdateWiki(v, db, "empty-section", "Summary", "Now has content.")
	if err != nil {
		t.Fatalf("HandleUpdateWiki: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(dir, "wiki/empty-section.md"))
	if err != nil {
		t.Fatalf("reading wiki page: %v", err)
	}
	s := string(content)

	if !strings.Contains(s, "Now has content.") {
		t.Errorf("expected new content in empty section, got:\n%s", s)
	}
	if !strings.Contains(s, "## Key Takeaways") {
		t.Errorf("Key Takeaways should be preserved, got:\n%s", s)
	}
}

func TestHandleUpdateWiki_CodeBlocksWithHashHash(t *testing.T) {
	page := `---
title: "Code Block Test"
tags: []
---

# Code Block Test

## Summary
Some text.

` + "```markdown" + `
## This is inside a code block
Not a real heading
` + "```" + `

## Notes
Real notes section.
`
	v, db, dir := setupWriteTestVault(t)
	if err := os.WriteFile(filepath.Join(dir, "wiki/code-block.md"), []byte(page), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}

	err := HandleUpdateWiki(v, db, "code-block", "Summary", "Updated summary.")
	if err != nil {
		t.Fatalf("HandleUpdateWiki: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(dir, "wiki/code-block.md"))
	if err != nil {
		t.Fatalf("reading wiki page: %v", err)
	}
	s := string(content)

	if !strings.Contains(s, "Updated summary.") {
		t.Errorf("expected updated summary, got:\n%s", s)
	}
	// The code block should be preserved as part of the content between Summary and Notes.
	// After update, Summary section ends at the next ## (Notes), so code block is removed with old content.
	if !strings.Contains(s, "## Notes") {
		t.Errorf("Notes section should be preserved, got:\n%s", s)
	}
	if !strings.Contains(s, "Real notes section.") {
		t.Errorf("Notes content should be preserved, got:\n%s", s)
	}
}

func TestHandleUpdateWiki_UpdatesLastUpdated(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	if err := os.WriteFile(filepath.Join(dir, "wiki/test-page.md"), []byte(wikiPageWithSections), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}

	err := HandleUpdateWiki(v, db, "test-page", "Summary", "Updated.")
	if err != nil {
		t.Fatalf("HandleUpdateWiki: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(dir, "wiki/test-page.md"))
	if err != nil {
		t.Fatalf("reading wiki page: %v", err)
	}
	s := string(content)

	if !strings.Contains(s, "last_updated:") {
		t.Errorf("expected last_updated in frontmatter, got:\n%s", s)
	}
	// Verify the date is in YYYY-MM-DD format and is today's date.
	today := time.Now().Format("2006-01-02")
	if !strings.Contains(s, "last_updated: "+today) {
		t.Errorf("expected last_updated to be %q, got:\n%s", today, s)
	}
	// Verify last_updated is inside frontmatter (between --- delimiters).
	parts := strings.SplitN(s, "---", 3)
	if len(parts) < 3 {
		t.Fatalf("expected frontmatter delimiters, got:\n%s", s)
	}
	if !strings.Contains(parts[1], "last_updated: "+today) {
		t.Errorf("last_updated should be inside frontmatter, got frontmatter:\n%s", parts[1])
	}
}

func TestHandleUpdateWiki_SectionNotFound(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	if err := os.WriteFile(filepath.Join(dir, "wiki/test-page.md"), []byte(wikiPageWithSections), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}

	err := HandleUpdateWiki(v, db, "test-page", "Nonexistent", "content")
	if err == nil {
		t.Fatalf("expected error for nonexistent section")
	}
	if !strings.Contains(err.Error(), "section") {
		t.Errorf("error should mention section, got: %v", err)
	}
}

func TestHandleUpdateWiki_RelatedSyncsEdges(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)

	page := `---
title: "Edge Test"
tags: []
---

# Edge Test

## Summary
Some content.

## Related
- [[old-link]] — Old
`
	if err := os.WriteFile(filepath.Join(dir, "wiki/edge-test.md"), []byte(page), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}

	// Insert initial edges.
	initialEdges := []store.Edge{
		{FromSlug: "edge-test", ToSlug: "old-link", Type: "wikilink"},
	}
	if err := db.UpsertEdgesFrom("edge-test", "wikilink", initialEdges); err != nil {
		t.Fatalf("inserting initial edges: %v", err)
	}

	// Update Related section with new links.
	err := HandleUpdateWiki(v, db, "edge-test", "Related", "- [[new-link-a]] — A\n- [[new-link-b]] — B")
	if err != nil {
		t.Fatalf("HandleUpdateWiki: %v", err)
	}

	// Check edges were synced.
	edges, err := db.GetOutboundEdges("edge-test")
	if err != nil {
		t.Fatalf("getting outbound edges: %v", err)
	}

	slugs := make(map[string]bool)
	for _, e := range edges {
		slugs[e.ToSlug] = true
	}

	if slugs["old-link"] {
		t.Errorf("old-link edge should be removed after Related update")
	}
	if !slugs["new-link-a"] {
		t.Errorf("new-link-a edge should be present after Related update")
	}
	if !slugs["new-link-b"] {
		t.Errorf("new-link-b edge should be present after Related update")
	}
}

func TestHandleUpdateWiki_PageNotFound(t *testing.T) {
	v, db, _ := setupWriteTestVault(t)

	err := HandleUpdateWiki(v, db, "nonexistent", "Summary", "content")
	if err == nil {
		t.Fatalf("expected error for nonexistent page")
	}
}

// ---------------------------------------------------------------------------
// HandleDeletePage
// ---------------------------------------------------------------------------

func TestHandleDeletePage_DeletesAllArtifacts(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)

	// Create wiki file, raw file, and index entry.
	wikiContent := `---
title: "Delete Me"
tags: [test]
---

# Delete Me

## Summary
Content to delete.
`
	if err := os.WriteFile(filepath.Join(dir, "wiki/delete-me.md"), []byte(wikiContent), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "raw/delete-me.md"), []byte("raw content"), 0o644); err != nil {
		t.Fatalf("writing raw page: %v", err)
	}

	indexContent := `# Wiki Index

Last updated: 2024-01-15

## Pages

- [[delete-me]] — Delete Me [test]
- [[keep-me]] — Keep Me [other]
`
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(indexContent), 0o644); err != nil {
		t.Fatalf("writing index: %v", err)
	}

	// Add bookmark record.
	if err := db.UpsertBookmark(&store.BookmarkRecord{
		WikiPath:      "wiki/delete-me.md",
		RawPath:       "raw/delete-me.md",
		Title:         "Delete Me",
		URL:           "https://example.com/delete",
		URLNormalized: "https://example.com/delete",
	}); err != nil {
		t.Fatalf("inserting bookmark: %v", err)
	}

	// Add edges.
	edges := []store.Edge{
		{FromSlug: "delete-me", ToSlug: "keep-me", Type: "wikilink"},
	}
	if err := db.UpsertEdgesFrom("delete-me", "wikilink", edges); err != nil {
		t.Fatalf("inserting edges: %v", err)
	}

	// Add inbound edge from another page.
	inbound := []store.Edge{
		{FromSlug: "other-page", ToSlug: "delete-me", Type: "wikilink"},
	}
	if err := db.UpsertEdgesFrom("other-page", "wikilink", inbound); err != nil {
		t.Fatalf("inserting inbound edge: %v", err)
	}

	result, err := HandleDeletePage(v, db, "delete-me")
	if err != nil {
		t.Fatalf("HandleDeletePage: %v", err)
	}

	// Wiki file should be deleted.
	if _, err := os.Stat(filepath.Join(dir, "wiki/delete-me.md")); !os.IsNotExist(err) {
		t.Errorf("wiki file should be deleted")
	}

	// Raw file should be deleted.
	if _, err := os.Stat(filepath.Join(dir, "raw/delete-me.md")); !os.IsNotExist(err) {
		t.Errorf("raw file should be deleted")
	}

	// Index should not contain the slug.
	idx, err := os.ReadFile(filepath.Join(dir, "index.md"))
	if err != nil {
		t.Fatalf("reading index: %v", err)
	}
	if strings.Contains(string(idx), "[[delete-me]]") {
		t.Errorf("index should not contain deleted slug, got:\n%s", string(idx))
	}
	// Other entries preserved.
	if !strings.Contains(string(idx), "[[keep-me]]") {
		t.Errorf("index should preserve other entries, got:\n%s", string(idx))
	}

	// All edges involving slug should be deleted.
	outbound, err := db.GetOutboundEdges("delete-me")
	if err != nil {
		t.Fatalf("getting outbound edges: %v", err)
	}
	if len(outbound) != 0 {
		t.Errorf("expected 0 outbound edges, got %d", len(outbound))
	}

	inboundAfter, err := db.GetInboundEdges("delete-me")
	if err != nil {
		t.Fatalf("getting inbound edges: %v", err)
	}
	if len(inboundAfter) != 0 {
		t.Errorf("expected 0 inbound edges, got %d", len(inboundAfter))
	}

	// Bookmark DB record should be deleted.
	rec, err := db.GetBookmarkByURL("https://example.com/delete")
	if err != nil {
		t.Fatalf("getting bookmark: %v", err)
	}
	if rec != nil {
		t.Errorf("bookmark record should be deleted")
	}

	// Result should contain dangling refs.
	if result.Slug != "delete-me" {
		t.Errorf("result slug = %q, want %q", result.Slug, "delete-me")
	}
	if len(result.DanglingRefs) != 1 || result.DanglingRefs[0] != "other-page" {
		t.Errorf("dangling refs = %v, want [other-page]", result.DanglingRefs)
	}
}

// TestHandleDeletePage_NoteSlug exercises the notes/<slug> path form (the
// note-path form, per issue #93): delete_page must resolve it to the note's
// flat wiki copy and remove the note's own source file and record too.
func TestHandleDeletePage_NoteSlug(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)

	writeDeleteFixture(t, dir, "wiki/my-note.md", noteWikiPage("My Note"))
	writeDeleteFixture(t, dir, "notes/my-note.md", "# My Note\nSource content.\n")
	writeDeleteFixture(t, dir, "index.md", "# Wiki Index\n\nLast updated: 2024-01-15\n\n## Pages\n\n- [[my-note]] — My Note [test]\n")
	if err := db.UpsertNote("notes/my-note.md", "abc123", "wiki/my-note.md"); err != nil {
		t.Fatalf("inserting note: %v", err)
	}

	result, err := HandleDeletePage(v, db, "notes/my-note")
	if err != nil {
		t.Fatalf("HandleDeletePage: %v", err)
	}

	assertFileGone(t, dir, "wiki/my-note.md")
	assertFileGone(t, dir, "notes/my-note.md")
	assertNoteRecord(t, db, "notes/my-note.md", false)
	if strings.Contains(readIndex(t, dir), "[[my-note]]") {
		t.Errorf("index should not contain deleted note slug")
	}
	if result.Slug != "my-note" {
		t.Errorf("result slug = %q, want %q", result.Slug, "my-note")
	}
}

func TestHandleDeletePage_InboundEdgesCollectedBeforeDelete(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)

	wikiContent := `---
title: "Target"
tags: []
---

# Target
`
	if err := os.WriteFile(filepath.Join(dir, "wiki/target.md"), []byte(wikiContent), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}
	indexContent := `# Wiki Index

Last updated: 2024-01-15

## Pages

- [[target]] — Target []
`
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(indexContent), 0o644); err != nil {
		t.Fatalf("writing index: %v", err)
	}

	// Multiple pages point to target.
	for _, from := range []string{"page-a", "page-b", "page-c"} {
		edges := []store.Edge{
			{FromSlug: from, ToSlug: "target", Type: "wikilink"},
		}
		if err := db.UpsertEdgesFrom(from, "wikilink", edges); err != nil {
			t.Fatalf("inserting edge from %s: %v", from, err)
		}
	}

	result, err := HandleDeletePage(v, db, "target")
	if err != nil {
		t.Fatalf("HandleDeletePage: %v", err)
	}

	// Should have all 3 dangling refs even though edges are now deleted.
	if len(result.DanglingRefs) != 3 {
		t.Errorf("expected 3 dangling refs, got %d: %v", len(result.DanglingRefs), result.DanglingRefs)
	}
}

func TestHandleDeletePage_NoRawFile(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)

	wikiContent := `---
title: "No Raw"
tags: []
---

# No Raw
`
	if err := os.WriteFile(filepath.Join(dir, "wiki/no-raw.md"), []byte(wikiContent), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}
	indexContent := `# Wiki Index

Last updated: 2024-01-15

## Pages

- [[no-raw]] — No Raw []
`
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(indexContent), 0o644); err != nil {
		t.Fatalf("writing index: %v", err)
	}

	// No raw file — should not error.
	result, err := HandleDeletePage(v, db, "no-raw")
	if err != nil {
		t.Fatalf("HandleDeletePage: %v", err)
	}
	if result.Slug != "no-raw" {
		t.Errorf("result slug = %q, want %q", result.Slug, "no-raw")
	}
}

func TestHandleDeletePage_PageNotFound(t *testing.T) {
	v, db, _ := setupWriteTestVault(t)

	_, err := HandleDeletePage(v, db, "nonexistent")
	if err == nil {
		t.Fatalf("expected error for nonexistent page")
	}
}

func TestHandleDeletePage_WrappedInFileLock(t *testing.T) {
	// This test verifies the function accepts and uses the store (which provides WithFileLock).
	// The actual locking is an integration concern, but we verify the function signature
	// and that it completes without error when all artifacts exist.
	v, db, dir := setupWriteTestVault(t)

	wikiContent := `---
title: "Lock Test"
tags: []
---

# Lock Test
`
	if err := os.WriteFile(filepath.Join(dir, "wiki/lock-test.md"), []byte(wikiContent), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}
	indexContent := `# Wiki Index

Last updated: 2024-01-15

## Pages

- [[lock-test]] — Lock Test []
`
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(indexContent), 0o644); err != nil {
		t.Fatalf("writing index: %v", err)
	}

	result, err := HandleDeletePage(v, db, "lock-test")
	if err != nil {
		t.Fatalf("HandleDeletePage: %v", err)
	}
	if result.Slug != "lock-test" {
		t.Errorf("result slug = %q, want %q", result.Slug, "lock-test")
	}
}

// ---------------------------------------------------------------------------
// Helper function unit tests
// ---------------------------------------------------------------------------

func TestParseSections_BasicSplit(t *testing.T) {
	body := `# Title

## Summary
Some summary.

## Key Takeaways
- Point one

## Related
- [[link]]
`
	sections := parseSections(body)
	if len(sections) != 4 { // preamble + 3 sections
		t.Fatalf("expected 4 sections, got %d", len(sections))
	}
	if sections[0].heading != "" {
		t.Errorf("preamble should have empty heading, got %q", sections[0].heading)
	}
	if sections[1].heading != "Summary" {
		t.Errorf("section 1 heading = %q, want %q", sections[1].heading, "Summary")
	}
	if sections[2].heading != "Key Takeaways" {
		t.Errorf("section 2 heading = %q, want %q", sections[2].heading, "Key Takeaways")
	}
	if sections[3].heading != "Related" {
		t.Errorf("section 3 heading = %q, want %q", sections[3].heading, "Related")
	}
}

func TestParseSections_CodeBlockPreservesHeadings(t *testing.T) {
	body := "## Real\nBefore code.\n```\n## Fake Heading\n```\n## Also Real\nAfter code.\n"
	sections := parseSections(body)
	// preamble (empty) + Real + Also Real = 3
	headings := make([]string, len(sections))
	for i, s := range sections {
		headings[i] = s.heading
	}
	if len(sections) != 3 {
		t.Fatalf("expected 3 sections, got %d: %v", len(sections), headings)
	}
	if sections[1].heading != "Real" {
		t.Errorf("section 1 heading = %q, want %q", sections[1].heading, "Real")
	}
	if !strings.Contains(sections[1].content, "## Fake Heading") {
		t.Errorf("code block heading should be in Real section content, got:\n%s", sections[1].content)
	}
	if sections[2].heading != "Also Real" {
		t.Errorf("section 2 heading = %q, want %q", sections[2].heading, "Also Real")
	}
}

func TestParseSections_RoundTrip(t *testing.T) {
	// parseSections absorbs trailing blank lines before ## headings into the
	// preceding section's content. This is by design — the heading prefix
	// ("## Heading\n") does not include the leading blank line. So a true
	// byte-for-byte round trip is only guaranteed when there are no blank
	// lines immediately before ## headings. We test that case here.
	body := "Preamble text.\n## Summary\nContent A.\n## Notes\nContent B.\n"
	sections := parseSections(body)
	var rebuilt strings.Builder
	for _, s := range sections {
		rebuilt.WriteString(s.raw())
	}
	if rebuilt.String() != body {
		t.Errorf("round-trip failed.\nInput:\n%q\nOutput:\n%q", body, rebuilt.String())
	}

	// Also verify that a round trip with blank lines at least preserves all content
	// (blank lines end up as trailing content of the preceding section).
	bodyWithBlanks := "Preamble.\n\n## A\nContent A.\n\n## B\nContent B.\n"
	sections2 := parseSections(bodyWithBlanks)
	var rebuilt2 strings.Builder
	for _, s := range sections2 {
		rebuilt2.WriteString(s.raw())
	}
	if rebuilt2.String() != bodyWithBlanks {
		// This is expected to match because blank lines are part of the
		// content of the preceding section.
		t.Errorf("round-trip with blanks failed.\nInput:\n%q\nOutput:\n%q", bodyWithBlanks, rebuilt2.String())
	}
}

func TestSplitFrontmatter_WithFrontmatter(t *testing.T) {
	content := "---\ntitle: Test\ntags: []\n---\n\n# Body\n"
	fm, body := splitFrontmatter(content)
	if !strings.HasPrefix(fm, "---") {
		t.Errorf("frontmatter should start with ---, got:\n%s", fm)
	}
	if !strings.HasSuffix(fm, "\n") {
		t.Errorf("frontmatter should end with newline, got:\n%q", fm)
	}
	if !strings.Contains(fm, "title: Test") {
		t.Errorf("frontmatter should contain title, got:\n%s", fm)
	}
	if !strings.HasPrefix(body, "\n# Body") {
		t.Errorf("body should start with the content after frontmatter, got:\n%q", body)
	}
}

func TestSplitFrontmatter_NoFrontmatter(t *testing.T) {
	content := "# No Frontmatter\nJust body.\n"
	fm, body := splitFrontmatter(content)
	if fm != "" {
		t.Errorf("expected empty frontmatter, got:\n%s", fm)
	}
	if body != content {
		t.Errorf("body should be entire content, got:\n%s", body)
	}
}

// TestSplitFrontmatter_ExactlyDelimiter covers content that is exactly "---"
// with nothing else. There's no room for a body-separating newline or a
// closing delimiter, so this must be treated as no-frontmatter: the whole
// content is returned as the body.
func TestSplitFrontmatter_ExactlyDelimiter(t *testing.T) {
	content := "---"
	fm, body := splitFrontmatter(content)
	if fm != "" {
		t.Errorf("expected empty frontmatter for bare %q, got:\n%q", content, fm)
	}
	if body != content {
		t.Errorf("expected body to be the whole content for bare %q, got:\n%q", content, body)
	}
}

// TestSplitFrontmatter_UnterminatedFrontmatter covers an opening "---\n" with
// no matching closing "---". Malformed/unterminated frontmatter must be
// treated as no-frontmatter (frontmatter == "", body == the whole content)
// rather than silently truncating or misparsing the content.
func TestSplitFrontmatter_UnterminatedFrontmatter(t *testing.T) {
	content := "---\ntitle: Unterminated\nno closing delimiter below\nmore body text\n"
	fm, body := splitFrontmatter(content)
	if fm != "" {
		t.Errorf("expected empty frontmatter for unterminated frontmatter, got:\n%q", fm)
	}
	if body != content {
		t.Errorf("expected body to be the whole content for unterminated frontmatter, got:\n%q", body)
	}
}

// TestHandleEditPage_MalformedFrontmatterTreatedAsBody pins the integration
// behavior for a wiki page whose leading "---" is never closed: since
// splitFrontmatter treats this as no-frontmatter, HandleEditPage does not
// preserve any part of the original content (frontmatter-looking or not) —
// consistent with its documented no-frontmatter case (see
// TestHandleEditPage_NoFrontmatterDoesNotFabricateIt) — and does not fabricate
// a frontmatter block for the new body either.
func TestHandleEditPage_MalformedFrontmatterTreatedAsBody(t *testing.T) {
	page := "---\ntitle: Unterminated\nno closing delimiter below\nOriginal content.\n"
	v, db, dir := setupWriteTestVault(t)
	if err := os.WriteFile(filepath.Join(dir, "wiki/malformed-fm.md"), []byte(page), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}

	err := HandleEditPage(v, db, "malformed-fm", "## Rewritten\nNew content.\n")
	if err != nil {
		t.Fatalf("HandleEditPage: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(dir, "wiki/malformed-fm.md"))
	if err != nil {
		t.Fatalf("reading wiki page: %v", err)
	}
	s := string(content)

	if strings.HasPrefix(s, "---") {
		t.Errorf("edit_page must not fabricate frontmatter for a page with unterminated frontmatter, got:\n%s", s)
	}
	if !strings.Contains(s, "## Rewritten") {
		t.Errorf("expected new body content, got:\n%s", s)
	}
	if strings.Contains(s, "Original content.") || strings.Contains(s, "Unterminated") {
		t.Errorf("old (unparsed) content should be replaced, got:\n%s", s)
	}
}

func TestUpsertFrontmatterField_AddsNew(t *testing.T) {
	fm := "---\ntitle: Test\ntags: []\n---\n"
	result := upsertFrontmatterField(fm, "last_updated", "2024-06-01")
	if !strings.Contains(result, "last_updated: 2024-06-01") {
		t.Errorf("expected last_updated field, got:\n%s", result)
	}
	// Should still have closing ---
	if !strings.Contains(result, "---") {
		t.Errorf("should preserve frontmatter delimiters, got:\n%s", result)
	}
}

func TestUpsertFrontmatterField_UpdatesExisting(t *testing.T) {
	fm := "---\ntitle: Test\nlast_updated: 2024-01-01\ntags: []\n---\n"
	result := upsertFrontmatterField(fm, "last_updated", "2024-06-01")
	if !strings.Contains(result, "last_updated: 2024-06-01") {
		t.Errorf("expected updated last_updated, got:\n%s", result)
	}
	if strings.Contains(result, "2024-01-01") {
		t.Errorf("old date should be replaced, got:\n%s", result)
	}
}

func TestHandleUpdateWiki_PreservesSectionHeading(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	if err := os.WriteFile(filepath.Join(dir, "wiki/test-page.md"), []byte(wikiPageWithSections), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}

	err := HandleUpdateWiki(v, db, "test-page", "Summary", "New content.")
	if err != nil {
		t.Fatalf("HandleUpdateWiki: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(dir, "wiki/test-page.md"))
	if err != nil {
		t.Fatalf("reading wiki page: %v", err)
	}
	s := string(content)

	// The ## Summary heading must still be present.
	if !strings.Contains(s, "## Summary") {
		t.Errorf("## Summary heading should be preserved, got:\n%s", s)
	}
	// Frontmatter should be preserved.
	if !strings.Contains(s, "title: \"Test Page\"") {
		t.Errorf("frontmatter title should be preserved, got:\n%s", s)
	}
	if !strings.Contains(s, "source: \"https://example.com/test\"") {
		t.Errorf("frontmatter source should be preserved, got:\n%s", s)
	}
}

func TestHandleUpdateWiki_NonRelatedDoesNotSyncEdges(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)

	page := "---\ntitle: Edge Test\ntags: []\n---\n\n# Edge Test\n\n## Summary\nOld.\n\n## Related\n- [[existing-link]] — Existing\n"
	if err := os.WriteFile(filepath.Join(dir, "wiki/edge-test.md"), []byte(page), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}

	// Insert initial edges.
	initialEdges := []store.Edge{
		{FromSlug: "edge-test", ToSlug: "existing-link", Type: "wikilink"},
	}
	if err := db.UpsertEdgesFrom("edge-test", "wikilink", initialEdges); err != nil {
		t.Fatalf("inserting initial edges: %v", err)
	}

	// Update Summary (NOT Related) — edges should remain unchanged.
	err := HandleUpdateWiki(v, db, "edge-test", "Summary", "Updated summary.")
	if err != nil {
		t.Fatalf("HandleUpdateWiki: %v", err)
	}

	edges, err := db.GetOutboundEdges("edge-test")
	if err != nil {
		t.Fatalf("getting outbound edges: %v", err)
	}
	if len(edges) != 1 || edges[0].ToSlug != "existing-link" {
		t.Errorf("edges should be unchanged after non-Related update, got: %v", edges)
	}
}

// ---------------------------------------------------------------------------
// HandleEditPage
// ---------------------------------------------------------------------------
//
// edit_page replaces the ENTIRE body of an existing wiki page in one call
// (superset of update_wiki, which is scoped to a single ## section). See
// docs/plans/plan-edit-page-mcp-tool.md. Frontmatter (title, source, tags,
// created) is system-owned: the tool preserves it verbatim and only bumps
// last_updated. All [[wikilinks]] in the new body — anywhere, not just under
// a "Related" heading — are re-derived as edges via db.UpsertEdgesFrom,
// replacing the slug's full outbound edge set.

const wikiPageForEditPage = `---
title: "Edit Page Test"
source: "https://example.com/edit-test"
created: 2024-01-10
tags:
  - test
  - edit
---

# Edit Page Test

## Summary
Original summary content.

## Key Takeaways
- Point one
- Point two

## Related
- [[old-link-a]] — Old A
- [[old-link-b]] — Old B
`

// writeEditPageFixture writes wikiPageForEditPage (or a custom page) to
// wiki/edit-page-test.md and returns its slug.
func writeEditPageFixture(t *testing.T, dir, page string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "wiki/edit-page-test.md"), []byte(page), 0o644); err != nil {
		t.Fatalf("writing wiki page fixture: %v", err)
	}
	return "edit-page-test"
}

func TestHandleEditPage_ReplacesWholeBody(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	slug := writeEditPageFixture(t, dir, wikiPageForEditPage)

	newBody := "## Overview\nCompletely rewritten page.\n\n## Details\nMore new content.\n"
	if err := HandleEditPage(v, db, slug, newBody); err != nil {
		t.Fatalf("HandleEditPage: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(dir, "wiki/edit-page-test.md"))
	if err != nil {
		t.Fatalf("reading wiki page: %v", err)
	}
	s := string(content)

	// New body content is present verbatim.
	if !strings.Contains(s, "## Overview") {
		t.Errorf("expected new '## Overview' heading, got:\n%s", s)
	}
	if !strings.Contains(s, "Completely rewritten page.") {
		t.Errorf("expected new body content, got:\n%s", s)
	}
	if !strings.Contains(s, "## Details") {
		t.Errorf("expected new '## Details' heading, got:\n%s", s)
	}

	// Old sections are entirely gone — this is a whole-body replace, not a
	// section-scoped merge.
	for _, old := range []string{"## Summary", "Original summary content.", "## Key Takeaways", "- Point one", "## Related", "old-link-a"} {
		if strings.Contains(s, old) {
			t.Errorf("old body content %q should be gone after edit_page, got:\n%s", old, s)
		}
	}
}

func TestHandleEditPage_PreservesFrontmatterAndBumpsLastUpdated(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	page := `---
title: "Edit Page Test"
source: "https://example.com/edit-test"
created: 2024-01-10
last_updated: 2024-01-11
tags:
  - test
  - edit
---

# Edit Page Test

## Summary
Original summary content.
`
	slug := writeEditPageFixture(t, dir, page)

	if err := HandleEditPage(v, db, slug, "## New\nNew body.\n"); err != nil {
		t.Fatalf("HandleEditPage: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(dir, "wiki/edit-page-test.md"))
	if err != nil {
		t.Fatalf("reading wiki page: %v", err)
	}
	s := string(content)

	// Frontmatter fields preserved verbatim.
	for _, want := range []string{
		`title: "Edit Page Test"`,
		`source: "https://example.com/edit-test"`,
		"created: 2024-01-10",
		"- test",
		"- edit",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("expected frontmatter to preserve %q, got:\n%s", want, s)
		}
	}

	// last_updated is bumped to today, old value gone.
	today := time.Now().Format("2006-01-02")
	if !strings.Contains(s, "last_updated: "+today) {
		t.Errorf("expected last_updated bumped to %q, got:\n%s", today, s)
	}
	if strings.Contains(s, "last_updated: 2024-01-11") {
		t.Errorf("old last_updated value should be replaced, got:\n%s", s)
	}

	// last_updated must be inside the frontmatter block, not the body.
	parts := strings.SplitN(s, "---", 3)
	if len(parts) < 3 {
		t.Fatalf("expected frontmatter delimiters, got:\n%s", s)
	}
	if !strings.Contains(parts[1], "last_updated: "+today) {
		t.Errorf("last_updated should be inside frontmatter, got frontmatter:\n%s", parts[1])
	}
}

func TestHandleEditPage_ProvenanceCannotBeStripped(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	slug := writeEditPageFixture(t, dir, wikiPageForEditPage)

	// The caller's new body itself contains frontmatter-looking text,
	// including an attempt to overwrite the provenance fields. This must be
	// treated as opaque body content, never merged into or replacing the
	// real system-owned frontmatter.
	maliciousBody := "---\n" +
		"title: \"Hacked Title\"\n" +
		"source: \"https://evil.example.com\"\n" +
		"---\n\n" +
		"Malicious body pretending to carry its own frontmatter.\n"

	if err := HandleEditPage(v, db, slug, maliciousBody); err != nil {
		t.Fatalf("HandleEditPage: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(dir, "wiki/edit-page-test.md"))
	if err != nil {
		t.Fatalf("reading wiki page: %v", err)
	}
	s := string(content)

	// The real (first) frontmatter block must still carry the original,
	// system-owned provenance fields.
	fm, _ := splitFrontmatter(s)
	if !strings.Contains(fm, `title: "Edit Page Test"`) {
		t.Errorf("frontmatter title must not be overridden by body content, got frontmatter:\n%s", fm)
	}
	if !strings.Contains(fm, `source: "https://example.com/edit-test"`) {
		t.Errorf("frontmatter source must not be overridden by body content, got frontmatter:\n%s", fm)
	}
	if strings.Contains(fm, "Hacked Title") || strings.Contains(fm, "evil.example.com") {
		t.Errorf("caller-supplied frontmatter-looking text must not leak into real frontmatter, got:\n%s", fm)
	}
}

func TestHandleEditPage_NewWikilinksAnywhereBecomeEdges(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	slug := writeEditPageFixture(t, dir, wikiPageForEditPage)

	// Wikilinks scattered across multiple sections, not just under "Related" —
	// this is the superset behavior over update_wiki.
	newBody := "## Summary\nSee [[foo-page]] for background.\n\n" +
		"## Notes\nAlso relevant: [[bar-page]] and [[baz-page]].\n"

	if err := HandleEditPage(v, db, slug, newBody); err != nil {
		t.Fatalf("HandleEditPage: %v", err)
	}

	edges, err := db.GetOutboundEdges(slug)
	if err != nil {
		t.Fatalf("getting outbound edges: %v", err)
	}

	got := make(map[string]bool)
	for _, e := range edges {
		got[e.ToSlug] = true
	}
	for _, want := range []string{"foo-page", "bar-page", "baz-page"} {
		if !got[want] {
			t.Errorf("expected edge to %q after edit_page, got edges: %v", want, edges)
		}
	}
}

func TestHandleEditPage_RemovedWikilinksDropEdges(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	slug := writeEditPageFixture(t, dir, wikiPageForEditPage)

	// Seed the edges that correspond to the fixture's original "Related"
	// section, as if a prior enrichment/edit had synced them.
	initialEdges := []store.Edge{
		{FromSlug: slug, ToSlug: "old-link-a", Type: "wikilink"},
		{FromSlug: slug, ToSlug: "old-link-b", Type: "wikilink"},
	}
	if err := db.UpsertEdgesFrom(slug, "wikilink", initialEdges); err != nil {
		t.Fatalf("inserting initial edges: %v", err)
	}

	// New body has no wikilinks to the old targets, and introduces one new
	// link. The full edge set for the slug must be replaced.
	newBody := "## Summary\nRewritten, references [[fresh-link]] only.\n"
	if err := HandleEditPage(v, db, slug, newBody); err != nil {
		t.Fatalf("HandleEditPage: %v", err)
	}

	edges, err := db.GetOutboundEdges(slug)
	if err != nil {
		t.Fatalf("getting outbound edges: %v", err)
	}

	got := make(map[string]bool)
	for _, e := range edges {
		got[e.ToSlug] = true
	}
	if got["old-link-a"] || got["old-link-b"] {
		t.Errorf("stale edges from removed wikilinks should be dropped, got edges: %v", edges)
	}
	if !got["fresh-link"] {
		t.Errorf("expected edge to fresh-link, got edges: %v", edges)
	}
	if len(edges) != 1 {
		t.Errorf("expected exactly 1 outbound edge after replace, got %d: %v", len(edges), edges)
	}
}

func TestHandleEditPage_NonExistentSlugReturnsError(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)

	err := HandleEditPage(v, db, "does-not-exist", "## Body\nSome content.\n")
	if err == nil {
		t.Fatalf("expected error for nonexistent slug")
	}

	if _, statErr := os.Stat(filepath.Join(dir, "wiki/does-not-exist.md")); !os.IsNotExist(statErr) {
		t.Errorf("edit_page must not create a wiki file for a nonexistent slug")
	}
}

func TestHandleEditPage_EmptyContentReturnsError(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	slug := writeEditPageFixture(t, dir, wikiPageForEditPage)

	err := HandleEditPage(v, db, slug, "")
	if err == nil {
		t.Fatalf("expected error for empty content")
	}

	// The existing page must be left untouched.
	content, readErr := os.ReadFile(filepath.Join(dir, "wiki/edit-page-test.md"))
	if readErr != nil {
		t.Fatalf("reading wiki page: %v", readErr)
	}
	if string(content) != wikiPageForEditPage {
		t.Errorf("wiki page should be unchanged after a rejected empty-content call, got:\n%s", string(content))
	}
}

func TestHandleEditPage_WhitespaceOnlyContentReturnsError(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	slug := writeEditPageFixture(t, dir, wikiPageForEditPage)

	err := HandleEditPage(v, db, slug, "\n\n  \n")
	if err == nil {
		t.Fatalf("expected error for whitespace-only content")
	}

	// The existing page must be left untouched: a whitespace-only body must
	// not sneak past the empty-content guard and silently wipe the page.
	content, readErr := os.ReadFile(filepath.Join(dir, "wiki/edit-page-test.md"))
	if readErr != nil {
		t.Fatalf("reading wiki page: %v", readErr)
	}
	if string(content) != wikiPageForEditPage {
		t.Errorf("wiki page should be unchanged after a rejected whitespace-only call, got:\n%s", string(content))
	}
}

func TestHandleEditPage_AllWikilinksRemovedClearsEdges(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	slug := writeEditPageFixture(t, dir, wikiPageForEditPage)

	// Seed edges via the handler itself, from a body with 2+ wikilinks.
	seedBody := "## Summary\nReferences [[link-a]] and [[link-b]].\n"
	if err := HandleEditPage(v, db, slug, seedBody); err != nil {
		t.Fatalf("HandleEditPage (seed): %v", err)
	}
	seeded, err := db.GetOutboundEdges(slug)
	if err != nil {
		t.Fatalf("getting outbound edges after seed: %v", err)
	}
	if len(seeded) != 2 {
		t.Fatalf("expected 2 seeded edges, got %d: %v", len(seeded), seeded)
	}

	// Edit again with a body containing no wikilinks at all.
	noLinksBody := "## Summary\nNo links here anymore.\n"
	if err := HandleEditPage(v, db, slug, noLinksBody); err != nil {
		t.Fatalf("HandleEditPage (clear): %v", err)
	}

	edges, err := db.GetOutboundEdges(slug)
	if err != nil {
		t.Fatalf("getting outbound edges after clear: %v", err)
	}
	if len(edges) != 0 {
		t.Errorf("expected 0 outbound edges after removing all wikilinks, got %d: %v", len(edges), edges)
	}
}

func TestHandleEditPage_WikilinksInCodeBlockAreNotEdges(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	slug := writeEditPageFixture(t, dir, wikiPageForEditPage)

	newBody := "## Summary\nSee [[real-link]] for details.\n\n" +
		"```\nExample: [[should-not-link]]\n```\n"

	if err := HandleEditPage(v, db, slug, newBody); err != nil {
		t.Fatalf("HandleEditPage: %v", err)
	}

	edges, err := db.GetOutboundEdges(slug)
	if err != nil {
		t.Fatalf("getting outbound edges: %v", err)
	}

	got := make(map[string]bool)
	for _, e := range edges {
		got[e.ToSlug] = true
	}
	if !got["real-link"] {
		t.Errorf("expected edge to real-link, got edges: %v", edges)
	}
	if got["should-not-link"] {
		t.Errorf("wikilink inside a fenced code block must not become an edge, got edges: %v", edges)
	}
	if len(edges) != 1 {
		t.Errorf("expected exactly 1 outbound edge, got %d: %v", len(edges), edges)
	}
}

func TestHandleEditPage_IndexUnchanged(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	slug := writeEditPageFixture(t, dir, wikiPageForEditPage)

	indexContent := `# Wiki Index

Last updated: 2024-01-15

## Pages

- [[edit-page-test]] — Edit Page Test [test, edit]
- [[other-page]] — Other Page [other]
`
	indexPath := filepath.Join(dir, "index.md")
	if err := os.WriteFile(indexPath, []byte(indexContent), 0o644); err != nil {
		t.Fatalf("writing index: %v", err)
	}

	// Body-only edit: frontmatter title/tags are untouched, so index.md
	// should require no update at all.
	if err := HandleEditPage(v, db, slug, "## New\nRewritten body, no frontmatter change.\n"); err != nil {
		t.Fatalf("HandleEditPage: %v", err)
	}

	after, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("reading index after edit: %v", err)
	}
	if string(after) != indexContent {
		t.Errorf("index.md should be byte-for-byte unchanged after edit_page.\nbefore:\n%s\nafter:\n%s", indexContent, string(after))
	}
}

func TestHandleEditPage_NormalizesTrailingNewline(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	slug := writeEditPageFixture(t, dir, wikiPageForEditPage)

	// Body supplied without a trailing newline.
	if err := HandleEditPage(v, db, slug, "## Body\nNo trailing newline in caller input."); err != nil {
		t.Fatalf("HandleEditPage: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(dir, "wiki/edit-page-test.md"))
	if err != nil {
		t.Fatalf("reading wiki page: %v", err)
	}
	s := string(content)

	if !strings.HasSuffix(s, "\n") {
		t.Errorf("written wiki page should end with exactly one trailing newline, got: %q", s)
	}
	if strings.HasSuffix(s, "\n\n") {
		t.Errorf("written wiki page should not end with multiple trailing newlines, got: %q", s)
	}
}

func TestHandleEditPage_NoFrontmatterDoesNotFabricateIt(t *testing.T) {
	// A wiki page with no frontmatter at all is an edge case explicitly
	// called out in the plan: edit_page must not fabricate a frontmatter
	// block (matching update_wiki's existing behavior for this case).
	page := "# No Frontmatter Page\n\n## Summary\nOriginal content.\n"
	v, db, dir := setupWriteTestVault(t)
	if err := os.WriteFile(filepath.Join(dir, "wiki/no-frontmatter.md"), []byte(page), 0o644); err != nil {
		t.Fatalf("writing wiki page: %v", err)
	}

	err := HandleEditPage(v, db, "no-frontmatter", "## Rewritten\nNew content.\n")
	if err != nil {
		t.Fatalf("HandleEditPage: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(dir, "wiki/no-frontmatter.md"))
	if err != nil {
		t.Fatalf("reading wiki page: %v", err)
	}
	s := string(content)

	if strings.HasPrefix(s, "---") {
		t.Errorf("edit_page must not fabricate frontmatter for a page that had none, got:\n%s", s)
	}
	if !strings.Contains(s, "## Rewritten") {
		t.Errorf("expected new body content, got:\n%s", s)
	}
	if strings.Contains(s, "Original content.") {
		t.Errorf("old body content should be replaced, got:\n%s", s)
	}
}

// writeDeleteFixture writes content to relPath under dir, creating parent dirs.
func writeDeleteFixture(t *testing.T, dir, relPath, content string) {
	t.Helper()
	full := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("creating dir for %s: %v", relPath, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("writing %s: %v", relPath, err)
	}
}

func noteWikiPage(title string) string {
	return "---\ntitle: \"" + title + "\"\ntags: [test]\n---\n\n# " + title + "\nWiki copy of the note.\n"
}

func assertFileGone(t *testing.T, dir, relPath string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, relPath)); !os.IsNotExist(err) {
		t.Errorf("%s should be deleted, stat err = %v", relPath, err)
	}
}

func assertFileKept(t *testing.T, dir, relPath, wantContent string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, relPath))
	if err != nil {
		t.Errorf("%s should still exist: %v", relPath, err)
		return
	}
	if string(got) != wantContent {
		t.Errorf("%s content changed:\ngot:  %q\nwant: %q", relPath, got, wantContent)
	}
}

func readIndex(t *testing.T, dir string) string {
	t.Helper()
	idx, err := os.ReadFile(filepath.Join(dir, "index.md"))
	if err != nil {
		t.Fatalf("reading index: %v", err)
	}
	return string(idx)
}

func assertNoteRecord(t *testing.T, db *store.Store, path string, wantFound bool) {
	t.Helper()
	_, found, err := db.GetNote(path)
	if err != nil {
		t.Fatalf("GetNote(%q): %v", path, err)
	}
	if found != wantFound {
		t.Errorf("GetNote(%q) found = %v, want %v", path, found, wantFound)
	}
}

// TestIssue93_DeleteByNotePath: delete_page must accept the notes/<slug> form
// (with or without .md) and resolve it to the note's flat wiki copy.
func TestIssue93_DeleteByNotePath(t *testing.T) {
	const noteContent = "# Foo\n\nMy own note.\n"

	for _, arg := range []string{"notes/foo", "notes/foo.md"} {
		t.Run("flat note via "+arg, func(t *testing.T) {
			v, db, dir := setupWriteTestVault(t)
			writeDeleteFixture(t, dir, "notes/foo.md", noteContent)
			writeDeleteFixture(t, dir, "wiki/foo.md", noteWikiPage("Foo"))
			writeDeleteFixture(t, dir, "index.md", "# Wiki Index\n\n## Pages\n\n- [[foo]] — Foo [test]\n")
			if err := db.UpsertNote("notes/foo.md", "h1", "wiki/foo.md"); err != nil {
				t.Fatalf("UpsertNote: %v", err)
			}
			// Seed an inbound edge (issue #93/#94 fix must still surface
			// dangling refs) and an outbound edge (must be cleaned up too).
			if err := db.UpsertEdgesFrom("other", "wikilink", []store.Edge{{FromSlug: "other", ToSlug: "foo", Type: "wikilink"}}); err != nil {
				t.Fatalf("seeding inbound edge: %v", err)
			}
			if err := db.UpsertEdgesFrom("foo", "wikilink", []store.Edge{{FromSlug: "foo", ToSlug: "related", Type: "wikilink"}}); err != nil {
				t.Fatalf("seeding outbound edge: %v", err)
			}

			result, err := HandleDeletePage(v, db, arg)
			if err != nil {
				t.Fatalf("HandleDeletePage(%q): %v", arg, err)
			}
			if result.Slug != "foo" {
				t.Errorf("result.Slug = %q, want %q", result.Slug, "foo")
			}
			if len(result.DanglingRefs) != 1 || result.DanglingRefs[0] != "other" {
				t.Errorf("DanglingRefs = %v, want [other]", result.DanglingRefs)
			}
			assertFileGone(t, dir, "wiki/foo.md")
			assertFileGone(t, dir, "notes/foo.md")
			if strings.Contains(readIndex(t, dir), "[[foo]]") {
				t.Errorf("index should not contain [[foo]]")
			}
			assertNoteRecord(t, db, "notes/foo.md", false)

			if inbound, err := db.GetInboundEdges("foo"); err != nil {
				t.Fatalf("GetInboundEdges: %v", err)
			} else if len(inbound) != 0 {
				t.Errorf("expected no inbound edges for foo after delete, got %v", inbound)
			}
			if outbound, err := db.GetOutboundEdges("foo"); err != nil {
				t.Fatalf("GetOutboundEdges: %v", err)
			} else if len(outbound) != 0 {
				t.Errorf("expected no outbound edges for foo after delete, got %v", outbound)
			}
		})
	}

	t.Run("subfolder note with suffixed slug leaves unrelated page", func(t *testing.T) {
		v, db, dir := setupWriteTestVault(t)
		unrelated := noteWikiPage("Unrelated Foo")
		writeDeleteFixture(t, dir, "notes/sub/foo.md", noteContent)
		writeDeleteFixture(t, dir, "wiki/foo-2.md", noteWikiPage("Foo"))
		writeDeleteFixture(t, dir, "wiki/foo.md", unrelated)
		writeDeleteFixture(t, dir, "index.md",
			"# Wiki Index\n\n## Pages\n\n- [[foo]] — Unrelated Foo [test]\n- [[foo-2]] — Foo [test]\n")
		if err := db.UpsertNote("notes/sub/foo.md", "h2", "wiki/foo-2.md"); err != nil {
			t.Fatalf("UpsertNote: %v", err)
		}
		// Seed an inbound edge to the suffixed slug and an outbound edge
		// from it, to verify both are collected/cleaned correctly.
		if err := db.UpsertEdgesFrom("other", "wikilink", []store.Edge{{FromSlug: "other", ToSlug: "foo-2", Type: "wikilink"}}); err != nil {
			t.Fatalf("seeding inbound edge: %v", err)
		}
		if err := db.UpsertEdgesFrom("foo-2", "wikilink", []store.Edge{{FromSlug: "foo-2", ToSlug: "related", Type: "wikilink"}}); err != nil {
			t.Fatalf("seeding outbound edge: %v", err)
		}

		result, err := HandleDeletePage(v, db, "notes/sub/foo")
		if err != nil {
			t.Fatalf("HandleDeletePage: %v", err)
		}
		if result.Slug != "foo-2" {
			t.Errorf("result.Slug = %q, want %q", result.Slug, "foo-2")
		}
		if len(result.DanglingRefs) != 1 || result.DanglingRefs[0] != "other" {
			t.Errorf("DanglingRefs = %v, want [other]", result.DanglingRefs)
		}
		assertFileGone(t, dir, "wiki/foo-2.md")
		assertFileGone(t, dir, "notes/sub/foo.md")
		assertNoteRecord(t, db, "notes/sub/foo.md", false)

		assertFileKept(t, dir, "wiki/foo.md", unrelated)
		idx := readIndex(t, dir)
		if strings.Contains(idx, "[[foo-2]]") {
			t.Errorf("index should not contain [[foo-2]]")
		}
		if !strings.Contains(idx, "[[foo]]") {
			t.Errorf("index should still contain unrelated [[foo]]")
		}

		if inbound, err := db.GetInboundEdges("foo-2"); err != nil {
			t.Fatalf("GetInboundEdges: %v", err)
		} else if len(inbound) != 0 {
			t.Errorf("expected no inbound edges for foo-2 after delete, got %v", inbound)
		}
		if outbound, err := db.GetOutboundEdges("foo-2"); err != nil {
			t.Fatalf("GetOutboundEdges: %v", err)
		} else if len(outbound) != 0 {
			t.Errorf("expected no outbound edges for foo-2 after delete, got %v", outbound)
		}
	})
}

// TestIssue94_DeletePageRemovesNoteSource: deleting a note's page must also
// delete the note's source file under notes/ and its note record.
func TestIssue94_DeletePageRemovesNoteSource(t *testing.T) {
	t.Run("bare slug deletes note in subfolder", func(t *testing.T) {
		v, db, dir := setupWriteTestVault(t)
		writeDeleteFixture(t, dir, "notes/sub/sync-test.md", "# Sync Test\n\nBody.\n")
		writeDeleteFixture(t, dir, "wiki/sync-test.md", noteWikiPage("Sync Test"))
		writeDeleteFixture(t, dir, "index.md", "# Wiki Index\n\n## Pages\n\n- [[sync-test]] — Sync Test [test]\n")
		if err := db.UpsertNote("notes/sub/sync-test.md", "h", "wiki/sync-test.md"); err != nil {
			t.Fatalf("UpsertNote: %v", err)
		}

		if _, err := HandleDeletePage(v, db, "sync-test"); err != nil {
			t.Fatalf("HandleDeletePage: %v", err)
		}
		assertFileGone(t, dir, "notes/sub/sync-test.md")
		assertFileGone(t, dir, "wiki/sync-test.md")
		if strings.Contains(readIndex(t, dir), "[[sync-test]]") {
			t.Errorf("index should not contain [[sync-test]]")
		}
		assertNoteRecord(t, db, "notes/sub/sync-test.md", false)
	})

	t.Run("suffixed slug deletes only the owning note", func(t *testing.T) {
		v, db, dir := setupWriteTestVault(t)
		const noteA = "# Foo\n\nNote A.\n"
		writeDeleteFixture(t, dir, "notes/a/foo.md", noteA)
		writeDeleteFixture(t, dir, "notes/b/foo.md", "# Foo\n\nNote B.\n")
		writeDeleteFixture(t, dir, "wiki/foo.md", noteWikiPage("Foo"))
		writeDeleteFixture(t, dir, "wiki/foo-2.md", noteWikiPage("Foo"))
		writeDeleteFixture(t, dir, "index.md",
			"# Wiki Index\n\n## Pages\n\n- [[foo]] — Foo [test]\n- [[foo-2]] — Foo [test]\n")
		if err := db.UpsertNote("notes/a/foo.md", "ha", "wiki/foo.md"); err != nil {
			t.Fatalf("UpsertNote a: %v", err)
		}
		if err := db.UpsertNote("notes/b/foo.md", "hb", "wiki/foo-2.md"); err != nil {
			t.Fatalf("UpsertNote b: %v", err)
		}

		if _, err := HandleDeletePage(v, db, "foo-2"); err != nil {
			t.Fatalf("HandleDeletePage: %v", err)
		}
		assertFileGone(t, dir, "notes/b/foo.md")
		assertFileGone(t, dir, "wiki/foo-2.md")
		assertFileKept(t, dir, "notes/a/foo.md", noteA)
		assertFileKept(t, dir, "wiki/foo.md", noteWikiPage("Foo"))
		assertNoteRecord(t, db, "notes/b/foo.md", false)
		assertNoteRecord(t, db, "notes/a/foo.md", true)

		idx := readIndex(t, dir)
		if !strings.Contains(idx, "[[foo]]") {
			t.Errorf("index should still contain [[foo]]")
		}
		if strings.Contains(idx, "[[foo-2]]") {
			t.Errorf("index should no longer contain [[foo-2]]")
		}
	})

	t.Run("duplicate wiki_path owners are both deleted (issue #95)", func(t *testing.T) {
		v, db, dir := setupWriteTestVault(t)
		writeDeleteFixture(t, dir, "notes/a/foo.md", "# Foo\n\nNote A.\n")
		writeDeleteFixture(t, dir, "notes/b/foo.md", "# Foo\n\nNote B.\n")
		writeDeleteFixture(t, dir, "wiki/foo.md", noteWikiPage("Foo"))
		writeDeleteFixture(t, dir, "index.md", "# Wiki Index\n\n## Pages\n\n- [[foo]] — Foo [test]\n")
		// Both records share the same wiki_path — the bug behind issue #95.
		if err := db.UpsertNote("notes/a/foo.md", "h1", "wiki/foo.md"); err != nil {
			t.Fatalf("UpsertNote a: %v", err)
		}
		if err := db.UpsertNote("notes/b/foo.md", "h2", "wiki/foo.md"); err != nil {
			t.Fatalf("UpsertNote b: %v", err)
		}

		result, err := HandleDeletePage(v, db, "foo")
		if err != nil {
			t.Fatalf("HandleDeletePage: %v", err)
		}
		if result.Slug != "foo" {
			t.Errorf("result.Slug = %q, want %q", result.Slug, "foo")
		}

		assertFileGone(t, dir, "notes/a/foo.md")
		assertFileGone(t, dir, "notes/b/foo.md")
		assertFileGone(t, dir, "wiki/foo.md")
		assertNoteRecord(t, db, "notes/a/foo.md", false)
		assertNoteRecord(t, db, "notes/b/foo.md", false)

		if strings.Contains(readIndex(t, dir), "[[foo]]") {
			t.Errorf("index should no longer contain [[foo]]")
		}
	})

	t.Run("duplicate wiki_path owners are both deleted via notes/ path form (issue #95)", func(t *testing.T) {
		v, db, dir := setupWriteTestVault(t)
		writeDeleteFixture(t, dir, "notes/a/foo.md", "# Foo\n\nNote A.\n")
		writeDeleteFixture(t, dir, "notes/b/foo.md", "# Foo\n\nNote B.\n")
		writeDeleteFixture(t, dir, "wiki/foo.md", noteWikiPage("Foo"))
		writeDeleteFixture(t, dir, "index.md", "# Wiki Index\n\n## Pages\n\n- [[foo]] — Foo [test]\n")
		// Both records share the same wiki_path, and the argument is given
		// in notes/ form rather than as the bare wiki slug.
		if err := db.UpsertNote("notes/a/foo.md", "h1", "wiki/foo.md"); err != nil {
			t.Fatalf("UpsertNote a: %v", err)
		}
		if err := db.UpsertNote("notes/b/foo.md", "h2", "wiki/foo.md"); err != nil {
			t.Fatalf("UpsertNote b: %v", err)
		}

		if _, err := HandleDeletePage(v, db, "notes/a/foo"); err != nil {
			t.Fatalf("HandleDeletePage: %v", err)
		}

		assertFileGone(t, dir, "notes/a/foo.md")
		assertFileGone(t, dir, "notes/b/foo.md")
		assertFileGone(t, dir, "wiki/foo.md")
		assertNoteRecord(t, db, "notes/a/foo.md", false)
		assertNoteRecord(t, db, "notes/b/foo.md", false)
	})
}

// TestHandleDeletePage_NotePathWithoutRecord: a notes/<slug> argument with no
// backing note record must fail without touching any files or the index.
func TestHandleDeletePage_NotePathWithoutRecord(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	const noteContent = "# Ghost\n\nBody.\n"
	writeDeleteFixture(t, dir, "notes/ghost.md", noteContent)
	writeDeleteFixture(t, dir, "wiki/ghost.md", noteWikiPage("Ghost"))
	writeDeleteFixture(t, dir, "index.md", "# Wiki Index\n\n## Pages\n\n- [[ghost]] — Ghost [test]\n")

	_, err := HandleDeletePage(v, db, "notes/ghost")
	if err == nil {
		t.Fatalf("expected an error for a notes/ path without a DB record")
	}
	// Only the resolveDeleteTarget note-lookup error (`note "notes/ghost.md"
	// not found`) contains the full note path with its .md suffix; the
	// pre-fix message (`wiki page "notes/ghost" not found`) does not.
	if !strings.Contains(err.Error(), "notes/ghost.md") {
		t.Errorf("error = %q, want it to contain %q", err.Error(), "notes/ghost.md")
	}

	assertFileKept(t, dir, "notes/ghost.md", noteContent)
	assertFileKept(t, dir, "wiki/ghost.md", noteWikiPage("Ghost"))
	if !strings.Contains(readIndex(t, dir), "[[ghost]]") {
		t.Errorf("index entry should be unchanged")
	}
}

// TestHandleDeletePage_BookmarkSlugDoesNotMatchUnrelatedNote guards against
// deriving a note's own file path from the wiki slug: an unrelated
// notes/foo.md on disk must never be treated as the owner of wiki/foo.md
// just because the slug happens to match. Only NotesByWikiPath's wiki_path
// column decides ownership (issue #93/#94).
func TestHandleDeletePage_BookmarkSlugDoesNotMatchUnrelatedNote(t *testing.T) {
	t.Run("unrelated note has a record pointing elsewhere", func(t *testing.T) {
		v, db, dir := setupWriteTestVault(t)
		const unrelatedNote = "# Foo\n\nUnrelated note.\n"
		writeDeleteFixture(t, dir, "wiki/foo.md", noteWikiPage("Foo"))
		writeDeleteFixture(t, dir, "raw/foo.md", "raw content\n")
		writeDeleteFixture(t, dir, "notes/foo.md", unrelatedNote)
		writeDeleteFixture(t, dir, "wiki/foo-2.md", noteWikiPage("Foo 2"))
		writeDeleteFixture(t, dir, "index.md",
			"# Wiki Index\n\n## Pages\n\n- [[foo]] — Foo [test]\n- [[foo-2]] — Foo 2 [test]\n")
		if err := db.UpsertBookmark(&store.BookmarkRecord{
			WikiPath:      "wiki/foo.md",
			RawPath:       "raw/foo.md",
			Title:         "Foo",
			URL:           "https://example.com/foo",
			URLNormalized: "https://example.com/foo",
			ProcessedAt:   time.Now(),
		}); err != nil {
			t.Fatalf("UpsertBookmark: %v", err)
		}
		if err := db.UpsertNote("notes/foo.md", "h1", "wiki/foo-2.md"); err != nil {
			t.Fatalf("UpsertNote: %v", err)
		}

		if _, err := HandleDeletePage(v, db, "foo"); err != nil {
			t.Fatalf("HandleDeletePage: %v", err)
		}

		assertFileGone(t, dir, "wiki/foo.md")
		assertFileGone(t, dir, "raw/foo.md")
		assertFileKept(t, dir, "wiki/foo-2.md", noteWikiPage("Foo 2"))
		assertFileKept(t, dir, "notes/foo.md", unrelatedNote)
		assertNoteRecord(t, db, "notes/foo.md", true)
		rec, err := db.GetBookmarkByURL("https://example.com/foo")
		if err != nil {
			t.Fatalf("GetBookmarkByURL: %v", err)
		}
		if rec != nil {
			t.Errorf("bookmark record should be deleted")
		}

		idx := readIndex(t, dir)
		if strings.Contains(idx, "[[foo]]") {
			t.Errorf("index should no longer contain [[foo]]")
		}
		if !strings.Contains(idx, "[[foo-2]]") {
			t.Errorf("index should still contain [[foo-2]]")
		}
	})

	t.Run("unrelated note has no record at all", func(t *testing.T) {
		v, db, dir := setupWriteTestVault(t)
		const unrelatedNote = "# Foo\n\nUnrelated, untracked note.\n"
		writeDeleteFixture(t, dir, "wiki/foo.md", noteWikiPage("Foo"))
		writeDeleteFixture(t, dir, "raw/foo.md", "raw content\n")
		writeDeleteFixture(t, dir, "notes/foo.md", unrelatedNote)
		writeDeleteFixture(t, dir, "index.md", "# Wiki Index\n\n## Pages\n\n- [[foo]] — Foo [test]\n")
		if err := db.UpsertBookmark(&store.BookmarkRecord{
			WikiPath:      "wiki/foo.md",
			RawPath:       "raw/foo.md",
			Title:         "Foo",
			URL:           "https://example.com/foo-notrack",
			URLNormalized: "https://example.com/foo-notrack",
			ProcessedAt:   time.Now(),
		}); err != nil {
			t.Fatalf("UpsertBookmark: %v", err)
		}

		if _, err := HandleDeletePage(v, db, "foo"); err != nil {
			t.Fatalf("HandleDeletePage: %v", err)
		}

		assertFileKept(t, dir, "notes/foo.md", unrelatedNote)
		// No UpsertNote call ever ran for notes/foo.md in this subtest, so
		// wantFound=false is true by construction; kept to document that the
		// delete must not fabricate a note record for an untracked file.
		assertNoteRecord(t, db, "notes/foo.md", false)
		rec, err := db.GetBookmarkByURL("https://example.com/foo-notrack")
		if err != nil {
			t.Fatalf("GetBookmarkByURL: %v", err)
		}
		if rec != nil {
			t.Errorf("bookmark record should be deleted")
		}
	})
}

// TestHandleDeletePage_NoteSourceAlreadyMissing: if the note record exists
// but its source file is already gone from disk, deletion still succeeds and
// cleans up the wiki file, index entry, and record.
func TestHandleDeletePage_NoteSourceAlreadyMissing(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	writeDeleteFixture(t, dir, "wiki/x.md", noteWikiPage("X"))
	writeDeleteFixture(t, dir, "index.md", "# Wiki Index\n\n## Pages\n\n- [[x]] — X [test]\n")
	if err := db.UpsertNote("notes/x.md", "h1", "wiki/x.md"); err != nil {
		t.Fatalf("UpsertNote: %v", err)
	}
	// notes/x.md is intentionally never written to disk.

	result, err := HandleDeletePage(v, db, "x")
	if err != nil {
		t.Fatalf("HandleDeletePage: %v", err)
	}
	if result.Slug != "x" {
		t.Errorf("result.Slug = %q, want %q", result.Slug, "x")
	}
	assertFileGone(t, dir, "wiki/x.md")
	if strings.Contains(readIndex(t, dir), "[[x]]") {
		t.Errorf("index should not contain [[x]]")
	}
	assertNoteRecord(t, db, "notes/x.md", false)
}

// TestHandleDeletePage_NoteSourceDeleteFailureAborts: if deleting the note's
// source file fails (e.g. it is actually a non-empty directory, so
// os.Remove returns an error other than "not exist"), the whole delete must
// abort before touching the wiki file, index, or DB records.
func TestHandleDeletePage_NoteSourceDeleteFailureAborts(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	wikiPage := noteWikiPage("X")
	writeDeleteFixture(t, dir, "wiki/x.md", wikiPage)
	writeDeleteFixture(t, dir, "index.md", "# Wiki Index\n\n## Pages\n\n- [[x]] — X [test]\n")
	if err := db.UpsertNote("notes/x.md", "h1", "wiki/x.md"); err != nil {
		t.Fatalf("UpsertNote: %v", err)
	}
	// Make notes/x.md a non-empty directory so os.Remove fails with
	// something other than "not exist".
	if err := os.MkdirAll(filepath.Join(dir, "notes/x.md", "child"), 0o755); err != nil {
		t.Fatalf("creating notes/x.md as a directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes/x.md", "child", "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("writing file inside notes/x.md: %v", err)
	}

	_, err := HandleDeletePage(v, db, "x")
	if err == nil {
		t.Fatalf("expected an error when the note source delete fails")
	}

	assertFileKept(t, dir, "wiki/x.md", wikiPage)
	if !strings.Contains(readIndex(t, dir), "[[x]]") {
		t.Errorf("index entry should be unchanged")
	}
	assertNoteRecord(t, db, "notes/x.md", true)
}

// TestHandleDeletePage_NoteRecordEmptyWikiPath: a note record with an empty
// wiki_path must fail rather than resolve to a bogus "wiki/.md" page, and
// must not delete anything.
//
// wiki/blank.md and its index entry are seeded deliberately: a sloppy fix
// that falls back to stripping the "notes/" prefix off the argument (i.e.
// treating "notes/blank" as slug "blank") would find and delete these real
// fixtures instead of failing. Without them, that sloppy fallback would
// also just get "wiki page not found" and the test couldn't tell it apart
// from the correct behavior.
func TestHandleDeletePage_NoteRecordEmptyWikiPath(t *testing.T) {
	v, db, dir := setupWriteTestVault(t)
	const noteContent = "# Blank\n\nBody.\n"
	writeDeleteFixture(t, dir, "notes/blank.md", noteContent)
	writeDeleteFixture(t, dir, "wiki/blank.md", noteWikiPage("Blank"))
	writeDeleteFixture(t, dir, "index.md", "# Wiki Index\n\n## Pages\n\n- [[blank]] — Blank [test]\n")
	if err := db.UpsertNote("notes/blank.md", "h1", ""); err != nil {
		t.Fatalf("UpsertNote: %v", err)
	}

	_, err := HandleDeletePage(v, db, "notes/blank")
	if err == nil {
		t.Fatalf("expected an error for a note record with an empty wiki_path")
	}
	// resolveDeleteTarget rejects the empty wiki_path directly with a clear,
	// actionable error instead of falling through to a bogus slug "" and
	// HandleDeletePage's generic "wiki page %q not found" check.
	const wantErr = `note "notes/blank.md" has no wiki page`
	if err.Error() != wantErr {
		t.Errorf("error = %q, want %q", err.Error(), wantErr)
	}

	assertFileKept(t, dir, "notes/blank.md", noteContent)
	assertFileKept(t, dir, "wiki/blank.md", noteWikiPage("Blank"))
	assertNoteRecord(t, db, "notes/blank.md", true)
	if !strings.Contains(readIndex(t, dir), "[[blank]]") {
		t.Errorf("index entry for blank should be unchanged")
	}
}

// TestIssue124_SlugPathTraversalRejected: delete_page, edit_page and
// update_wiki must reject a slug that is not a flat wiki slug (contains "/",
// "\" or "..") before touching any file — wiki/ is flat by contract (ADR-029).
func TestIssue124_SlugPathTraversalRejected(t *testing.T) {
	const (
		noteContent  = "# Foo\n\n## Body\nMy own note.\n"
		indexContent = "# Wiki Index\n\n## Pages\n\n- [[foo]] — Foo [test]\n"
	)

	setup := func(t *testing.T) (*vault.Vault, *store.Store, string) {
		t.Helper()
		v, db, dir := setupWriteTestVault(t)
		writeDeleteFixture(t, dir, "notes/foo.md", noteContent)
		writeDeleteFixture(t, dir, "wiki/foo.md", noteWikiPage("Foo"))
		writeDeleteFixture(t, dir, "index.md", indexContent)
		if err := db.UpsertNote("notes/foo.md", "h1", "wiki/foo.md"); err != nil {
			t.Fatalf("UpsertNote: %v", err)
		}
		return v, db, dir
	}

	// update_wiki is exercised with both a section the note has (Body) and
	// one index.md has (Pages), so an unguarded call would rewrite either file.
	handlers := []struct {
		name string
		call func(v *vault.Vault, db *store.Store, slug string) error
	}{
		{"delete_page", func(v *vault.Vault, db *store.Store, slug string) error {
			_, err := HandleDeletePage(v, db, slug)
			return err
		}},
		{"edit_page", func(v *vault.Vault, db *store.Store, slug string) error {
			return HandleEditPage(v, db, slug, "overwritten")
		}},
		{"update_wiki Body", func(v *vault.Vault, db *store.Store, slug string) error {
			return HandleUpdateWiki(v, db, slug, "Body", "pwned")
		}},
		{"update_wiki Pages", func(v *vault.Vault, db *store.Store, slug string) error {
			return HandleUpdateWiki(v, db, slug, "Pages", "pwned")
		}},
	}
	slugs := []string{"../notes/foo", "../index", "a/b", `..\index`, ""}

	for _, h := range handlers {
		for _, slug := range slugs {
			t.Run(h.name+" "+slug, func(t *testing.T) {
				v, db, dir := setup(t)

				// wantErr pins the expected error to validateWikiSlug's own
				// output for this exact slug. Several of these slugs (e.g.
				// "a/b", `..\index`) don't resolve to any fixture on disk,
				// so a bare err != nil check would pass just as well on a
				// reverted fix via an unrelated "not found" error. Matching
				// the validator's exact message proves the rejection came
				// from validateWikiSlug itself, independent of what files
				// happen to exist.
				wantErr := validateWikiSlug(slug)
				if wantErr == nil {
					t.Fatalf("validateWikiSlug(%q) = nil; test assumptions are stale", slug)
				}

				err := h.call(v, db, slug)
				if err == nil {
					t.Fatalf("%s(%q): expected error, got nil", h.name, slug)
				}
				if err.Error() != wantErr.Error() {
					t.Errorf("%s(%q): error = %q, want validateWikiSlug's error %q", h.name, slug, err.Error(), wantErr.Error())
				}
				quoted := fmt.Sprintf("%q", slug)
				if !strings.Contains(err.Error(), quoted) {
					t.Errorf("%s(%q): error %q does not name the rejected slug", h.name, slug, err.Error())
				}
				assertFileKept(t, dir, "notes/foo.md", noteContent)
				assertFileKept(t, dir, "index.md", indexContent)
				assertFileKept(t, dir, "wiki/foo.md", noteWikiPage("Foo"))
				assertNoteRecord(t, db, "notes/foo.md", true)
			})
		}
	}

	t.Run("documented notes/ form still deletes the note's page", func(t *testing.T) {
		v, db, dir := setup(t)

		result, err := HandleDeletePage(v, db, "notes/foo")
		if err != nil {
			t.Fatalf("HandleDeletePage(%q): %v", "notes/foo", err)
		}
		if result.Slug != "foo" {
			t.Errorf("result.Slug = %q, want %q", result.Slug, "foo")
		}
		assertFileGone(t, dir, "wiki/foo.md")
		assertFileGone(t, dir, "notes/foo.md")
		if strings.Contains(readIndex(t, dir), "[[foo]]") {
			t.Errorf("index should not contain [[foo]]")
		}
		assertNoteRecord(t, db, "notes/foo.md", false)
	})
}

// TestIssue124_DeleteTarget_NoteWikiPathTraversalRejected exercises the
// defence-in-depth check inside resolveDeleteTarget's notes/-branch: even if
// a note record's own wiki_path column somehow escapes wiki/ (bad data from
// elsewhere, not reachable via the public API today), delete_page must
// reject it via validateWikiSlug rather than deriving a slug from it and
// joining that into a file path (issue #124).
func TestIssue124_DeleteTarget_NoteWikiPathTraversalRejected(t *testing.T) {
	const wikiABContent = "---\ntitle: \"A B\"\ntags: [test]\n---\n\n# A B\nShould never be touched.\n"

	tests := []struct {
		name     string
		wikiPath string
		wantSlug string // the slug validateWikiSlug will see, for the expected error
	}{
		{"wiki_path escapes via dotdot", "wiki/../index.md", "../index"},
		{"wiki_path contains a subfolder", "wiki/a/b.md", "a/b"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, db, dir := setupWriteTestVault(t)
			const noteContent = "# Evil\n\nBody.\n"
			writeDeleteFixture(t, dir, "notes/evil.md", noteContent)
			writeDeleteFixture(t, dir, "index.md", "# Wiki Index\n\n## Pages\n\n")
			writeDeleteFixture(t, dir, "wiki/a/b.md", wikiABContent)

			if err := db.UpsertNote("notes/evil.md", "h1", tt.wikiPath); err != nil {
				t.Fatalf("UpsertNote: %v", err)
			}

			_, err := HandleDeletePage(v, db, "notes/evil")
			if err == nil {
				t.Fatal("expected an error for a note record with an escaping wiki_path")
			}

			wantSlugErr := validateWikiSlug(tt.wantSlug)
			if wantSlugErr == nil {
				t.Fatalf("validateWikiSlug(%q) = nil; test assumptions are stale", tt.wantSlug)
			}
			wantErr := fmt.Sprintf("note %q has invalid wiki path: %s", "notes/evil.md", wantSlugErr.Error())
			if err.Error() != wantErr {
				t.Errorf("error = %q, want %q", err.Error(), wantErr)
			}

			assertFileKept(t, dir, "notes/evil.md", noteContent)
			assertFileKept(t, dir, "index.md", "# Wiki Index\n\n## Pages\n\n")
			assertFileKept(t, dir, "wiki/a/b.md", wikiABContent)
			assertNoteRecord(t, db, "notes/evil.md", true)
		})
	}
}

// TestIssue124_DeleteTarget_NotesPathDotDotIsSafe exercises the notes/
// branch of resolveDeleteTarget with a slug argument that itself contains
// ".." after the "notes/" prefix (e.g. "notes/../index"). Unlike the wiki/
// branch, this is never dangerous: the literal string "notes/../index.md" is
// looked up via db.GetNote, which simply won't match any note record — no
// file path is ever joined or read. This proves the notes/ branch is safe by
// construction (a DB miss), not because of a validateWikiSlug call.
func TestIssue124_DeleteTarget_NotesPathDotDotIsSafe(t *testing.T) {
	const indexContent = "# Wiki Index\n\n## Pages\n\n"
	v, db, dir := setupWriteTestVault(t)
	writeDeleteFixture(t, dir, "index.md", indexContent)

	_, err := HandleDeletePage(v, db, "notes/../index")
	if err == nil {
		t.Fatal("expected an error: no note record matches the derived path")
	}
	wantErr := `note "notes/../index.md" not found`
	if err.Error() != wantErr {
		t.Errorf("error = %q, want %q", err.Error(), wantErr)
	}
	assertFileKept(t, dir, "index.md", indexContent)
}
