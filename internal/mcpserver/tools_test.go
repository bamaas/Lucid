package mcpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"lucidvault/internal/store"
	"lucidvault/internal/vault"
)

const testSoulContent = "# Soul\n\nI am a test user."

const testIndexContent = `# Wiki Index

Last updated: 2024-01-15

## Pages

- [[kubernetes-networking]] — Kubernetes Networking Deep Dive [kubernetes, networking, cni]
- [[gitops]] — GitOps with ArgoCD [gitops, argocd, kubernetes]
- [[notes/aks-thoughts]] — AKS Thoughts [azure, kubernetes]
`

const testWikiKubernetesNetworking = `---
title: "Kubernetes Networking Deep Dive"
source: "https://example.com/k8s-networking"
date_saved: 2024-01-15
tags:
  - kubernetes
  - networking
  - cni
type: bookmark
---

# Kubernetes Networking Deep Dive

## Summary
A deep dive into Kubernetes networking concepts.

## Key Takeaways
- CNI plugins handle pod networking
- Service mesh adds observability

## Related
- [[gitops]] — Related deployment practices
- [[notes/aks-thoughts]] — Personal AKS notes
- [[nonexistent-page]] — This page doesn't exist

---

*Source: [K8s Networking](https://example.com/k8s-networking) | Raw: [[2024-01-15-kubernetes-networking.md]]*
`

const testWikiGitops = `---
title: "GitOps with ArgoCD"
source: "https://example.com/gitops"
date_saved: 2024-01-20
tags:
  - gitops
  - argocd
  - kubernetes
type: bookmark
---

# GitOps with ArgoCD

## Summary
An overview of GitOps practices using ArgoCD.

## Key Takeaways
- Declarative deployments via Git
- Automated sync with drift detection
`

const testNoteContent = `---
title: "AKS Thoughts"
tags:
  - azure
  - kubernetes
---

# AKS Thoughts

My personal notes on Azure Kubernetes Service.
Networking in AKS is surprisingly complex.
`

const testRawContent = `---
title: "Kubernetes Networking Deep Dive"
source: "https://example.com/k8s-networking"
date_saved: 2024-01-15
tags:
  - kubernetes
  - networking
  - cni
type: bookmark
---

Full raw scraped content of the Kubernetes networking article goes here.
It is much longer than the wiki summary.
`

// testNoteDeepSubfolder and testNoteDeepTopLevel deliberately share a file
// stem ("deep.md") at two different depths under notes/ so a test can prove
// that filepath.Clean("notes/sub/../deep.md") -> "notes/deep.md" actually
// resolves to the top-level file's content, not the subfolder one's
// (issue #124 — subfolders under notes/ must stay allowed, but cleaning
// must still resolve to the real target).
const testNoteDeepSubfolder = `# Deep

Subfolder note.
`

const testNoteDeepTopLevel = `# Deep Top

Top-level note with the same file stem.
`

// setupTestVault creates a temporary vault directory with fixture files
// and returns a *vault.Vault and the temp directory path.
func setupTestVault(t *testing.T) (*vault.Vault, string) {
	t.Helper()

	dir := t.TempDir()

	// Create directory structure.
	for _, sub := range []string{"wiki", "notes", "raw"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatalf("creating %s dir: %v", sub, err)
		}
	}

	// Write fixture files.
	fixtures := map[string]string{
		"soul.md":                       testSoulContent,
		"index.md":                      testIndexContent,
		"wiki/kubernetes-networking.md": testWikiKubernetesNetworking,
		"wiki/gitops.md":                testWikiGitops,
		"notes/aks-thoughts.md":         testNoteContent,
		"raw/2024-01-15-kubernetes-networking.md": testRawContent,
	}

	for rel, content := range fixtures {
		path := filepath.Join(dir, rel)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("writing %s: %v", rel, err)
		}
	}

	v := vault.New(dir)
	return v, dir
}

// ---------------------------------------------------------------------------
// get_soul
// ---------------------------------------------------------------------------

func TestHandleGetSoul(t *testing.T) {
	t.Run("returns soul content", func(t *testing.T) {
		v, _ := setupTestVault(t)
		result, err := HandleGetSoul(v)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result != testSoulContent {
			t.Errorf("got %q, want %q", result, testSoulContent)
		}
	})

	t.Run("missing soul.md returns message not error", func(t *testing.T) {
		dir := t.TempDir()
		v := vault.New(dir)
		result, err := HandleGetSoul(v)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result == "" {
			t.Error("expected a non-empty message when soul.md is missing")
		}
	})
}

// ---------------------------------------------------------------------------
// search_index
// ---------------------------------------------------------------------------

func TestHandleSearchIndex(t *testing.T) {
	v, _ := setupTestVault(t)

	t.Run("match by title keyword", func(t *testing.T) {
		results, err := HandleSearchIndex(v, "networking")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) == 0 {
			t.Fatal("expected at least one result")
		}
		found := false
		for _, r := range results {
			if r.Slug == "kubernetes-networking" {
				found = true
			}
		}
		if !found {
			t.Error("expected kubernetes-networking in results")
		}
	})

	t.Run("match by tag", func(t *testing.T) {
		results, err := HandleSearchIndex(v, "argocd")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) == 0 {
			t.Fatal("expected at least one result")
		}
		found := false
		for _, r := range results {
			if r.Slug == "gitops" {
				found = true
			}
		}
		if !found {
			t.Error("expected gitops in results")
		}
	})

	t.Run("match by slug", func(t *testing.T) {
		results, err := HandleSearchIndex(v, "aks-thoughts")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) == 0 {
			t.Fatal("expected at least one result")
		}
		if results[0].Type != "note" {
			t.Errorf("expected type 'note', got %q", results[0].Type)
		}
	})

	t.Run("case insensitive", func(t *testing.T) {
		results, err := HandleSearchIndex(v, "KUBERNETES")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) < 2 {
			t.Fatalf("expected at least 2 results for KUBERNETES, got %d", len(results))
		}
	})

	t.Run("no matches returns empty", func(t *testing.T) {
		results, err := HandleSearchIndex(v, "nonexistent-query-xyz")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) != 0 {
			t.Errorf("expected empty results, got %d", len(results))
		}
	})

	t.Run("results are valid JSON-serializable", func(t *testing.T) {
		results, err := HandleSearchIndex(v, "kubernetes")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		data, err := json.Marshal(results)
		if err != nil {
			t.Fatalf("failed to marshal results: %v", err)
		}
		if len(data) == 0 {
			t.Error("expected non-empty JSON")
		}
	})

	t.Run("multi-word query with AND semantics matches when terms hit different fields", func(t *testing.T) {
		// "kubernetes networking" — "kubernetes" matches slug/tags, "networking" matches title/tags.
		// Both terms must match for the entry to be returned.
		results, err := HandleSearchIndex(v, "kubernetes networking")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) == 0 {
			t.Fatal("expected at least one result for multi-word query 'kubernetes networking'")
		}
		found := false
		for _, r := range results {
			if r.Slug == "kubernetes-networking" {
				found = true
			}
		}
		if !found {
			t.Errorf("expected kubernetes-networking in results for 'kubernetes networking', got: %+v", results)
		}
	})

	t.Run("multi-word query with one non-matching term returns no match", func(t *testing.T) {
		// "kubernetes zzznomatch" — "zzznomatch" does not appear anywhere,
		// so AND semantics must return empty results.
		results, err := HandleSearchIndex(v, "kubernetes zzznomatch")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) != 0 {
			t.Errorf("expected no results when one term doesn't match, got %d: %+v", len(results), results)
		}
	})

	t.Run("whitespace-only query returns empty results", func(t *testing.T) {
		results, err := HandleSearchIndex(v, "   ")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) != 0 {
			t.Errorf("expected empty results for whitespace-only query, got %d", len(results))
		}
	})

	t.Run("result cap at maxSearchResults", func(t *testing.T) {
		// Build an index with >50 matching entries.
		dir := t.TempDir()
		v2 := vault.New(dir)

		var lines []string
		lines = append(lines, "# Wiki Index\n")
		for i := range 60 {
			lines = append(lines, fmt.Sprintf("- [[slug-%03d]] — Title %03d [testtag]", i, i))
		}
		indexContent := strings.Join(lines, "\n")
		if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(indexContent), 0o644); err != nil {
			t.Fatalf("writing index: %v", err)
		}

		results, err := HandleSearchIndex(v2, "testtag")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) != 50 {
			t.Errorf("expected exactly 50 results (cap), got %d", len(results))
		}
	})
}

// ---------------------------------------------------------------------------
// read_wiki
// ---------------------------------------------------------------------------

func TestHandleReadWiki(t *testing.T) {
	v, _ := setupTestVault(t)

	t.Run("valid slug returns content", func(t *testing.T) {
		content, err := HandleReadWiki(v, "kubernetes-networking")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if content == "" {
			t.Error("expected non-empty content")
		}
		if content != testWikiKubernetesNetworking {
			t.Error("content does not match expected wiki page")
		}
	})

	t.Run("invalid slug returns error", func(t *testing.T) {
		_, err := HandleReadWiki(v, "does-not-exist")
		if err == nil {
			t.Error("expected error for non-existent slug")
		}
	})

	t.Run("path traversal rejected", func(t *testing.T) {
		_, err := HandleReadWiki(v, "../../etc/passwd")
		if err == nil {
			t.Error("expected error for path traversal attempt")
		}
	})
}

// ---------------------------------------------------------------------------
// grep_vault
// ---------------------------------------------------------------------------

func TestHandleGrepVault(t *testing.T) {
	v, _ := setupTestVault(t)

	t.Run("finds matches in wiki", func(t *testing.T) {
		results, err := HandleGrepVault(v, "CNI", "wiki")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) == 0 {
			t.Fatal("expected at least one match for CNI in wiki")
		}
	})

	t.Run("case insensitive matching", func(t *testing.T) {
		results, err := HandleGrepVault(v, "cni", "wiki")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) == 0 {
			t.Fatal("expected case-insensitive match for cni")
		}
	})

	t.Run("default scope is wiki", func(t *testing.T) {
		results, err := HandleGrepVault(v, "CNI", "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) == 0 {
			t.Fatal("expected matches with default (empty) scope")
		}
	})

	t.Run("scope notes finds note content", func(t *testing.T) {
		results, err := HandleGrepVault(v, "AKS", "notes")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) == 0 {
			t.Fatal("expected match for AKS in notes scope")
		}
	})

	t.Run("scope raw finds raw content", func(t *testing.T) {
		results, err := HandleGrepVault(v, "scraped", "raw")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) == 0 {
			t.Fatal("expected match for scraped in raw scope")
		}
	})

	t.Run("no matches returns empty", func(t *testing.T) {
		results, err := HandleGrepVault(v, "zzz-no-match-zzz", "wiki")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) != 0 {
			t.Errorf("expected empty results, got %d", len(results))
		}
	})

	t.Run("results contain file and line info", func(t *testing.T) {
		results, err := HandleGrepVault(v, "CNI", "wiki")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) == 0 {
			t.Fatal("expected results")
		}
		r := results[0]
		if r.File == "" {
			t.Error("expected non-empty File field")
		}
		if r.Line == 0 {
			t.Error("expected non-zero Line field")
		}
		if r.Content == "" {
			t.Error("expected non-empty Content field")
		}
	})
}

// ---------------------------------------------------------------------------
// read_note
// ---------------------------------------------------------------------------

func TestHandleReadNote(t *testing.T) {
	v, _ := setupTestVault(t)

	t.Run("valid note path returns content", func(t *testing.T) {
		content, err := HandleReadNote(v, "notes/aks-thoughts.md")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if content != testNoteContent {
			t.Error("content does not match expected note")
		}
	})

	t.Run("path not starting with notes/ rejected", func(t *testing.T) {
		_, err := HandleReadNote(v, "wiki/gitops.md")
		if err == nil {
			t.Error("expected error for path not starting with notes/")
		}
	})

	t.Run("missing note returns error", func(t *testing.T) {
		_, err := HandleReadNote(v, "notes/nonexistent.md")
		if err == nil {
			t.Error("expected error for missing note")
		}
	})

	t.Run("path traversal rejected", func(t *testing.T) {
		_, err := HandleReadNote(v, "notes/../../etc/passwd")
		if err == nil {
			t.Error("expected error for path traversal attempt")
		}
	})

	// These two cases use their own isolated vault (rather than the shared
	// setupTestVault fixtures) so adding notes/sub/deep.md and notes/deep.md
	// doesn't perturb note counts asserted by unrelated tests that share
	// that fixture set (e.g. TestHandleVaultOverview).
	deepDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(deepDir, "notes/sub"), 0o755); err != nil {
		t.Fatalf("creating notes/sub dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(deepDir, "notes/sub/deep.md"), []byte(testNoteDeepSubfolder), 0o644); err != nil {
		t.Fatalf("writing notes/sub/deep.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(deepDir, "notes/deep.md"), []byte(testNoteDeepTopLevel), 0o644); err != nil {
		t.Fatalf("writing notes/deep.md: %v", err)
	}
	deepV := vault.New(deepDir)

	t.Run("subfolder path still allowed", func(t *testing.T) {
		content, err := HandleReadNote(deepV, "notes/sub/deep.md")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if content != testNoteDeepSubfolder {
			t.Errorf("content = %q, want %q", content, testNoteDeepSubfolder)
		}
	})

	t.Run("cleaned traversal that stays under notes/ is still allowed", func(t *testing.T) {
		// "notes/sub/../deep.md" cleans to "notes/deep.md" — a different
		// file than "notes/sub/deep.md". Asserting the top-level content
		// (not the subfolder's, and not an error) proves subfolder
		// traversal that stays under notes/ resolves to the real,
		// cleaned target rather than merely not erroring by coincidence.
		content, err := HandleReadNote(deepV, "notes/sub/../deep.md")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if content != testNoteDeepTopLevel {
			t.Errorf("content = %q, want %q (notes/deep.md, the cleaned target)", content, testNoteDeepTopLevel)
		}
	})
}

// ---------------------------------------------------------------------------
// read_raw
// ---------------------------------------------------------------------------

func TestHandleReadRaw(t *testing.T) {
	v, _ := setupTestVault(t)

	t.Run("valid filename returns content", func(t *testing.T) {
		content, err := HandleReadRaw(v, "2024-01-15-kubernetes-networking.md")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if content != testRawContent {
			t.Error("content does not match expected raw file")
		}
	})

	t.Run("missing file returns error", func(t *testing.T) {
		_, err := HandleReadRaw(v, "nonexistent-file.md")
		if err == nil {
			t.Error("expected error for missing raw file")
		}
	})

	t.Run("path separator in filename rejected", func(t *testing.T) {
		_, err := HandleReadRaw(v, "../wiki/gitops.md")
		if err == nil {
			t.Error("expected error for path with separators")
		}
	})

	t.Run("dotdot in filename rejected", func(t *testing.T) {
		_, err := HandleReadRaw(v, "../../etc/passwd")
		if err == nil {
			t.Error("expected error for dotdot in filename")
		}
	})

	t.Run("backslash in filename rejected", func(t *testing.T) {
		filename := `..\raw`
		_, err := HandleReadRaw(v, filename)
		wantErr := validateWikiSlug(filename)
		if err == nil {
			t.Fatal("expected error for backslash in filename")
		}
		if wantErr == nil || err.Error() != wantErr.Error() {
			t.Errorf("error = %v, want validateWikiSlug's error %v", err, wantErr)
		}
	})

	t.Run("empty filename rejected", func(t *testing.T) {
		_, err := HandleReadRaw(v, "")
		wantErr := validateWikiSlug("")
		if err == nil {
			t.Fatal("expected error for empty filename")
		}
		if wantErr == nil || err.Error() != wantErr.Error() {
			t.Errorf("error = %v, want validateWikiSlug's error %v", err, wantErr)
		}
	})
}

// ---------------------------------------------------------------------------
// related_notes
// ---------------------------------------------------------------------------

func TestHandleRelatedNotes(t *testing.T) {
	v, _ := setupTestVault(t)

	t.Run("extracts links and checks existence", func(t *testing.T) {
		results, err := HandleRelatedNotes(v, "kubernetes-networking")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		// The wiki page links to: gitops, notes/aks-thoughts, nonexistent-page,
		// and 2024-01-15-kubernetes-networking.md (in the raw source line).
		// We expect at least the three semantic links.
		if len(results) < 3 {
			t.Fatalf("expected at least 3 related entries, got %d: %+v", len(results), results)
		}

		bySlug := make(map[string]RelatedEntry)
		for _, r := range results {
			bySlug[r.Slug] = r
		}

		// gitops exists as wiki/gitops.md
		if entry, ok := bySlug["gitops"]; !ok {
			t.Error("expected gitops in related entries")
		} else {
			if !entry.Exists {
				t.Error("gitops should exist")
			}
			if entry.Title == "" {
				t.Error("expected non-empty title for gitops")
			}
		}

		// notes/aks-thoughts exists as notes/aks-thoughts.md
		if entry, ok := bySlug["notes/aks-thoughts"]; !ok {
			t.Error("expected notes/aks-thoughts in related entries")
		} else if !entry.Exists {
			t.Error("notes/aks-thoughts should exist")
		}

		// nonexistent-page does not exist
		if entry, ok := bySlug["nonexistent-page"]; !ok {
			t.Error("expected nonexistent-page in related entries")
		} else if entry.Exists {
			t.Error("nonexistent-page should not exist")
		}
	})

	t.Run("missing page returns error", func(t *testing.T) {
		_, err := HandleRelatedNotes(v, "totally-missing-slug")
		if err == nil {
			t.Error("expected error for non-existent slug")
		}
	})
}

// ---------------------------------------------------------------------------
// add_bookmark
// ---------------------------------------------------------------------------

func TestHandleAddBookmark(t *testing.T) {
	t.Run("happy path with url title and tags", func(t *testing.T) {
		v, dir := setupTestVault(t)

		filename, err := HandleAddBookmark(v, "https://example.com/article", "Some Title", []string{"tag1", "tag2"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if filename != "some-title.md" {
			t.Errorf("expected filename %q, got %q", "some-title.md", filename)
		}

		// Read back the created file.
		content, err := os.ReadFile(filepath.Join(dir, "inbox", filename))
		if err != nil {
			t.Fatalf("reading created file: %v", err)
		}

		body := string(content)

		// Verify frontmatter contains title.
		if !strings.Contains(body, `title: Some Title`) {
			t.Errorf("expected title in frontmatter, got:\n%s", body)
		}

		// Verify frontmatter contains tags.
		if !strings.Contains(body, "tag1") || !strings.Contains(body, "tag2") {
			t.Errorf("expected tags in frontmatter, got:\n%s", body)
		}

		// Verify URL is in the body (after frontmatter).
		if !strings.Contains(body, "https://example.com/article") {
			t.Errorf("expected URL in body, got:\n%s", body)
		}

		// Verify frontmatter delimiters.
		if !strings.HasPrefix(body, "---\n") {
			t.Errorf("expected file to start with frontmatter delimiter, got:\n%s", body)
		}
		if strings.Count(body, "---") < 2 {
			t.Errorf("expected opening and closing frontmatter delimiters, got:\n%s", body)
		}
	})

	t.Run("url only derives slug from url", func(t *testing.T) {
		v, dir := setupTestVault(t)

		filename, err := HandleAddBookmark(v, "https://example.com/go-testing-guide", "", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if filename != "examplecom-go-testing-guide.md" {
			t.Errorf("expected filename %q, got %q", "examplecom-go-testing-guide.md", filename)
		}

		// File should exist in inbox.
		path := filepath.Join(dir, "inbox", filename)
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("reading created file: %v", err)
		}

		body := string(content)

		// URL should be in the body.
		if !strings.Contains(body, "https://example.com/go-testing-guide") {
			t.Errorf("expected URL in body, got:\n%s", body)
		}

		// Tags should be empty.
		if !strings.Contains(body, "tags: []") {
			t.Errorf("expected empty tags, got:\n%s", body)
		}
	})

	t.Run("empty url returns error", func(t *testing.T) {
		v, _ := setupTestVault(t)

		_, err := HandleAddBookmark(v, "", "Some Title", nil)
		if err == nil {
			t.Error("expected error for empty URL")
		}
	})

	t.Run("invalid url returns error", func(t *testing.T) {
		v, _ := setupTestVault(t)

		_, err := HandleAddBookmark(v, "not-a-url", "Title", nil)
		if err == nil {
			t.Error("expected error for invalid URL")
		}
	})

	t.Run("ftp url returns error", func(t *testing.T) {
		v, _ := setupTestVault(t)

		_, err := HandleAddBookmark(v, "ftp://files.example.com/doc", "Title", nil)
		if err == nil {
			t.Error("expected error for non-http URL")
		}
	})

	t.Run("path traversal in title is sanitized", func(t *testing.T) {
		v, dir := setupTestVault(t)

		filename, err := HandleAddBookmark(v, "https://example.com/safe", "../../etc/passwd", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		// Filename must not contain path separators.
		if strings.Contains(filename, "/") || strings.Contains(filename, "\\") {
			t.Errorf("filename contains path separator: %q", filename)
		}

		// Filename must not contain "..".
		if strings.Contains(filename, "..") {
			t.Errorf("filename contains path traversal: %q", filename)
		}

		// The file should exist inside inbox/, not elsewhere.
		path := filepath.Join(dir, "inbox", filename)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			t.Errorf("expected file at %s but it doesn't exist", path)
		}
	})
}

// ---------------------------------------------------------------------------
// add_note
// ---------------------------------------------------------------------------

func TestHandleAddNote(t *testing.T) {
	t.Run("happy path with title content and tags", func(t *testing.T) {
		v, dir := setupTestVault(t)

		filename, err := HandleAddNote(v, "My Test Note", "This is the note body.\n\nWith multiple paragraphs.", []string{"golang", "testing"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if filename != "my-test-note.md" {
			t.Errorf("expected filename %q, got %q", "my-test-note.md", filename)
		}

		// Read back the created file.
		content, err := os.ReadFile(filepath.Join(dir, "notes", filename))
		if err != nil {
			t.Fatalf("reading created file: %v", err)
		}

		body := string(content)

		// Verify frontmatter has date.
		if !strings.Contains(body, "date:") {
			t.Errorf("expected date in frontmatter, got:\n%s", body)
		}

		// Verify tags in frontmatter.
		if !strings.Contains(body, "golang") || !strings.Contains(body, "testing") {
			t.Errorf("expected tags in frontmatter, got:\n%s", body)
		}

		// Verify H1 title.
		if !strings.Contains(body, "# My Test Note") {
			t.Errorf("expected H1 title, got:\n%s", body)
		}

		// Verify content body.
		if !strings.Contains(body, "This is the note body.") {
			t.Errorf("expected content in body, got:\n%s", body)
		}

		// Verify frontmatter delimiters.
		if !strings.HasPrefix(body, "---\n") {
			t.Errorf("expected file to start with frontmatter delimiter, got:\n%s", body)
		}
	})

	t.Run("no tags creates file with empty tags", func(t *testing.T) {
		v, dir := setupTestVault(t)

		filename, err := HandleAddNote(v, "Tagless Note", "Some content here.", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		content, err := os.ReadFile(filepath.Join(dir, "notes", filename))
		if err != nil {
			t.Fatalf("reading created file: %v", err)
		}

		body := string(content)

		// Tags should be empty.
		if !strings.Contains(body, "tags: []") {
			t.Errorf("expected empty tags in frontmatter, got:\n%s", body)
		}

		// Date should still be present.
		if !strings.Contains(body, "date:") {
			t.Errorf("expected date in frontmatter, got:\n%s", body)
		}
	})

	t.Run("colliding titles keep both notes", func(t *testing.T) {
		// A fresh, empty vault: setupTestVault's fixtures already seed
		// notes/aks-thoughts.md, which would pre-empt the very collision
		// this test is designed to exercise.
		dir := t.TempDir()
		v := vault.New(dir)

		filename1, err := HandleAddNote(v, "AKS thoughts", "First note content.", []string{"v1"})
		if err != nil {
			t.Fatalf("unexpected error creating first note: %v", err)
		}
		if filename1 != "aks-thoughts.md" {
			t.Fatalf("expected filename %q, got %q", "aks-thoughts.md", filename1)
		}

		firstContentBefore, err := os.ReadFile(filepath.Join(dir, "notes", filename1))
		if err != nil {
			t.Fatalf("reading first note: %v", err)
		}

		filename2, err := HandleAddNote(v, "AKS Thoughts!", "Second note content.", []string{"v2"})
		if err != nil {
			t.Fatalf("unexpected error creating second note: %v", err)
		}
		if filename2 != "aks-thoughts-2.md" {
			t.Errorf("expected filename %q, got %q", "aks-thoughts-2.md", filename2)
		}

		// The first file must be byte-for-byte unchanged by the second call.
		firstContentAfter, err := os.ReadFile(filepath.Join(dir, "notes", filename1))
		if err != nil {
			t.Fatalf("re-reading first note: %v", err)
		}
		if string(firstContentAfter) != string(firstContentBefore) {
			t.Errorf("expected first note to remain byte-for-byte unchanged by the second call\nbefore:\n%s\nafter:\n%s", firstContentBefore, firstContentAfter)
		}
		if strings.Contains(string(firstContentAfter), "Second note content.") {
			t.Errorf("expected first note not to contain the second call's content, got:\n%s", firstContentAfter)
		}

		secondContent, err := os.ReadFile(filepath.Join(dir, "notes", filename2))
		if err != nil {
			t.Fatalf("reading second note: %v", err)
		}
		if !strings.Contains(string(secondContent), "Second note content.") {
			t.Errorf("expected second note to contain the new content, got:\n%s", secondContent)
		}

		// The H1 heading and tags must reflect what the caller gave the
		// second call, not anything derived from the colliding slug.
		if !strings.Contains(string(secondContent), "# AKS Thoughts!") {
			t.Errorf("expected second note H1 heading %q, got:\n%s", "# AKS Thoughts!", secondContent)
		}
		if !strings.Contains(string(secondContent), "v2") {
			t.Errorf("expected second note tags to include %q, got:\n%s", "v2", secondContent)
		}
	})

	t.Run("third collision gets a dash-3 suffix", func(t *testing.T) {
		dir := t.TempDir()
		v := vault.New(dir)

		if _, err := HandleAddNote(v, "AKS thoughts", "First.", nil); err != nil {
			t.Fatalf("unexpected error creating first note: %v", err)
		}
		if _, err := HandleAddNote(v, "AKS Thoughts!", "Second.", nil); err != nil {
			t.Fatalf("unexpected error creating second note: %v", err)
		}

		filename3, err := HandleAddNote(v, "aks thoughts", "Third.", nil)
		if err != nil {
			t.Fatalf("unexpected error creating third note: %v", err)
		}
		if filename3 != "aks-thoughts-3.md" {
			t.Errorf("expected filename %q, got %q", "aks-thoughts-3.md", filename3)
		}

		content, err := os.ReadFile(filepath.Join(dir, "notes", filename3))
		if err != nil {
			t.Fatalf("reading third note: %v", err)
		}
		if !strings.Contains(string(content), "Third.") {
			t.Errorf("expected third note to contain its own content, got:\n%s", content)
		}

		// The first two notes must survive the third call untouched.
		firstContent, err := os.ReadFile(filepath.Join(dir, "notes", "aks-thoughts.md"))
		if err != nil {
			t.Fatalf("reading first note: %v", err)
		}
		if !strings.Contains(string(firstContent), "First.") {
			t.Errorf("expected first note to still contain %q, got:\n%s", "First.", firstContent)
		}
		if strings.Contains(string(firstContent), "Third.") {
			t.Errorf("expected first note not to contain the third call's content, got:\n%s", firstContent)
		}

		secondContent, err := os.ReadFile(filepath.Join(dir, "notes", "aks-thoughts-2.md"))
		if err != nil {
			t.Fatalf("reading second note: %v", err)
		}
		if !strings.Contains(string(secondContent), "Second.") {
			t.Errorf("expected second note to still contain %q, got:\n%s", "Second.", secondContent)
		}
		if strings.Contains(string(secondContent), "Third.") {
			t.Errorf("expected second note not to contain the third call's content, got:\n%s", secondContent)
		}
	})

	t.Run("exhausted suffixes returns error without modifying existing files", func(t *testing.T) {
		dir := t.TempDir()
		v := vault.New(dir)
		notesDir := filepath.Join(dir, "notes")
		if err := os.MkdirAll(notesDir, 0o755); err != nil {
			t.Fatalf("creating notes dir: %v", err)
		}

		const slug = "exhausted-slug-note"

		// All 100 filename slots: <slug>.md plus <slug>-2.md ... <slug>-100.md.
		var filenames []string
		filenames = append(filenames, slug+".md")
		for n := 2; n <= 100; n++ {
			filenames = append(filenames, fmt.Sprintf("%s-%d.md", slug, n))
		}
		if len(filenames) != 100 {
			t.Fatalf("test setup error: expected 100 filenames, got %d", len(filenames))
		}

		existingContent := make(map[string]string, len(filenames))
		for _, fn := range filenames {
			content := fmt.Sprintf("existing content for %s\n", fn)
			if err := os.WriteFile(filepath.Join(notesDir, fn), []byte(content), 0o644); err != nil {
				t.Fatalf("pre-creating %s: %v", fn, err)
			}
			existingContent[fn] = content
		}

		_, err := HandleAddNote(v, "Exhausted Slug Note", "New content that must not land anywhere.", nil)
		if err == nil {
			t.Fatal("expected an error when all 100 filename slots are taken")
		}
		if !strings.Contains(err.Error(), slug) {
			t.Errorf("expected error to name the slug %q, got: %v", slug, err)
		}

		// None of the 100 pre-created files may have been modified.
		for _, fn := range filenames {
			got, readErr := os.ReadFile(filepath.Join(notesDir, fn))
			if readErr != nil {
				t.Fatalf("reading %s: %v", fn, readErr)
			}
			if string(got) != existingContent[fn] {
				t.Errorf("expected %s to remain unchanged\nbefore:\n%s\nafter:\n%s", fn, existingContent[fn], got)
			}
		}

		// No extra file should have been created, and none should be missing.
		entries, readDirErr := os.ReadDir(notesDir)
		if readDirErr != nil {
			t.Fatalf("reading notes dir: %v", readDirErr)
		}
		if len(entries) != 100 {
			t.Errorf("expected exactly 100 files in notes dir, got %d", len(entries))
		}
	})

	t.Run("pre-existing user file is not overwritten", func(t *testing.T) {
		dir := t.TempDir()
		v := vault.New(dir)
		notesDir := filepath.Join(dir, "notes")
		if err := os.MkdirAll(notesDir, 0o755); err != nil {
			t.Fatalf("creating notes dir: %v", err)
		}

		const slug = "legacy-note"
		userContent := "Just a note I wrote myself in Obsidian, no frontmatter.\n"
		if err := os.WriteFile(filepath.Join(notesDir, slug+".md"), []byte(userContent), 0o644); err != nil {
			t.Fatalf("pre-creating user file: %v", err)
		}

		filename, err := HandleAddNote(v, "Legacy Note", "Content written through MCP.", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if filename != slug+"-2.md" {
			t.Errorf("expected filename %q, got %q", slug+"-2.md", filename)
		}

		originalAfter, err := os.ReadFile(filepath.Join(notesDir, slug+".md"))
		if err != nil {
			t.Fatalf("reading original user file: %v", err)
		}
		if string(originalAfter) != userContent {
			t.Errorf("expected user-authored file to remain unchanged\nbefore:\n%s\nafter:\n%s", userContent, originalAfter)
		}

		newContent, err := os.ReadFile(filepath.Join(notesDir, filename))
		if err != nil {
			t.Fatalf("reading new note: %v", err)
		}
		if !strings.Contains(string(newContent), "Content written through MCP.") {
			t.Errorf("expected new note to contain the MCP-provided content, got:\n%s", newContent)
		}
	})

	t.Run("directory with slug name is treated as a collision", func(t *testing.T) {
		// O_EXCL returns EEXIST for a pre-existing directory just as it does
		// for a pre-existing file, so the suffix logic must skip it too.
		dir := t.TempDir()
		v := vault.New(dir)
		notesDir := filepath.Join(dir, "notes")
		if err := os.MkdirAll(notesDir, 0o755); err != nil {
			t.Fatalf("creating notes dir: %v", err)
		}

		const slug = "dir-collision-note"
		if err := os.MkdirAll(filepath.Join(notesDir, slug+".md"), 0o755); err != nil {
			t.Fatalf("pre-creating colliding directory: %v", err)
		}

		filename, err := HandleAddNote(v, "Dir Collision Note", "Content.", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if filename != slug+"-2.md" {
			t.Errorf("expected filename %q, got %q", slug+"-2.md", filename)
		}
	})

	t.Run("concurrent colliding calls get distinct filenames", func(t *testing.T) {
		dir := t.TempDir()
		v := vault.New(dir)

		const n = 20
		start := make(chan struct{})
		var wg sync.WaitGroup
		filenames := make([]string, n)
		errs := make([]error, n)

		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				filename, err := HandleAddNote(v, "Race Note", fmt.Sprintf("body %d", i), nil)
				filenames[i] = filename
				errs[i] = err
			}(i)
		}
		close(start)
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("goroutine %d: unexpected error: %v", i, err)
			}
		}

		seen := make(map[string]int, n)
		for _, filename := range filenames {
			seen[filename]++
		}
		if len(seen) != n {
			t.Errorf("expected %d distinct filenames, got %d distinct: %v", n, len(seen), filenames)
		}
		for filename, count := range seen {
			if count != 1 {
				t.Errorf("filename %q was claimed by %d goroutines, want exactly 1", filename, count)
			}
		}

		notesDir := filepath.Join(dir, "notes")
		entries, err := os.ReadDir(notesDir)
		if err != nil {
			t.Fatalf("reading notes dir: %v", err)
		}
		if len(entries) != n {
			t.Errorf("expected exactly %d files in notes dir, got %d", n, len(entries))
		}

		// Each file must carry exactly one body marker, and every body index
		// from 0..n-1 must appear exactly once across all files. Matching on
		// "body %d\n" (not a bare substring) avoids "body 1" false-matching
		// inside "body 10".
		bodySeen := make(map[int]int, n)
		for _, filename := range filenames {
			content, readErr := os.ReadFile(filepath.Join(notesDir, filename))
			if readErr != nil {
				t.Fatalf("reading %s: %v", filename, readErr)
			}
			matches := 0
			for i := 0; i < n; i++ {
				if strings.Contains(string(content), fmt.Sprintf("body %d\n", i)) {
					matches++
					bodySeen[i]++
				}
			}
			if matches != 1 {
				t.Errorf("file %s: expected exactly one body marker, found %d\ncontent:\n%s", filename, matches, content)
			}
		}
		for i := 0; i < n; i++ {
			if bodySeen[i] != 1 {
				t.Errorf("body %d expected to appear exactly once across all files, appeared %d times", i, bodySeen[i])
			}
		}
	})

	t.Run("notes dir not writable surfaces an error, not filename exhaustion", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("skipping: running as root bypasses directory permissions")
		}

		dir := t.TempDir()
		v := vault.New(dir)
		notesDir := filepath.Join(dir, "notes")
		if err := os.MkdirAll(notesDir, 0o755); err != nil {
			t.Fatalf("creating notes dir: %v", err)
		}
		if err := os.Chmod(notesDir, 0o555); err != nil {
			t.Fatalf("chmod notes dir: %v", err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(notesDir, 0o755); err != nil {
				t.Fatalf("restoring notes dir permissions: %v", err)
			}
		})

		probePath := filepath.Join(notesDir, "probe")
		if err := os.WriteFile(probePath, nil, 0o644); err == nil {
			_ = os.Remove(probePath)
			t.Skip("filesystem does not enforce permissions")
		}

		_, err := HandleAddNote(v, "Permission Denied Note", "Some content.", nil)
		if err == nil {
			t.Fatal("expected an error when the notes dir is not writable")
		}
		if strings.Contains(err.Error(), "no available filename") {
			t.Errorf("expected a permission error, not filename exhaustion, got: %v", err)
		}
		if !errors.Is(err, fs.ErrPermission) {
			t.Errorf("expected fs.ErrPermission, got: %v", err)
		}

		entries, readErr := os.ReadDir(notesDir)
		if readErr != nil {
			t.Fatalf("reading notes dir: %v", readErr)
		}
		if len(entries) != 0 {
			t.Errorf("expected no file to be created, got %d entries", len(entries))
		}
	})

	t.Run("empty title returns error", func(t *testing.T) {
		v, _ := setupTestVault(t)

		_, err := HandleAddNote(v, "", "Some content.", nil)
		if err == nil {
			t.Error("expected error for empty title")
		}
	})

	t.Run("empty content returns error", func(t *testing.T) {
		v, _ := setupTestVault(t)

		_, err := HandleAddNote(v, "Has Title", "", nil)
		if err == nil {
			t.Error("expected error for empty content")
		}
	})
}

// ---------------------------------------------------------------------------
// parseTags
// ---------------------------------------------------------------------------

func TestParseTags(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{"empty string", "", nil},
		{"single tag", "golang", []string{"golang"}},
		{"two tags", "golang, testing", []string{"golang", "testing"}},
		{"extra whitespace", "  golang , testing , ", []string{"golang", "testing"}},
		{"only commas", ",,", nil},
		{"whitespace only", "  ", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseTags(tt.input)
			if len(got) != len(tt.want) {
				t.Fatalf("parseTags(%q) = %v, want %v", tt.input, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("parseTags(%q)[%d] = %q, want %q", tt.input, i, got[i], tt.want[i])
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// slugFromURL
// ---------------------------------------------------------------------------

func TestSlugFromURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
	}{
		{"full path", "https://example.com/go-testing-guide", "examplecom-go-testing-guide"},
		{"root with slash", "https://example.com/", "examplecom"},
		{"root no slash", "https://example.com", "examplecom"},
		{"subdomain with path", "https://sub.example.com/a/b/c", "subexamplecom-a-b-c"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := slugFromURL(tt.url)
			if got != tt.want {
				t.Errorf("slugFromURL(%q) = %q, want %q", tt.url, got, tt.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// add_bookmark: overwrite
// ---------------------------------------------------------------------------

func TestHandleAddBookmark_overwrite(t *testing.T) {
	v, dir := setupTestVault(t)

	filename1, err := HandleAddBookmark(v, "https://example.com/v1", "Overwrite Test", []string{"v1"})
	if err != nil {
		t.Fatalf("first bookmark: %v", err)
	}

	filename2, err := HandleAddBookmark(v, "https://example.com/v2", "Overwrite Test", []string{"v2"})
	if err != nil {
		t.Fatalf("second bookmark: %v", err)
	}

	if filename1 != filename2 {
		t.Errorf("expected same filename, got %q and %q", filename1, filename2)
	}

	content, err := os.ReadFile(filepath.Join(dir, "inbox", filename2))
	if err != nil {
		t.Fatalf("reading overwritten file: %v", err)
	}

	body := string(content)
	if strings.Contains(body, "https://example.com/v1") {
		t.Error("expected old URL to be overwritten")
	}
	if !strings.Contains(body, "https://example.com/v2") {
		t.Errorf("expected new URL, got:\n%s", body)
	}
}

// ---------------------------------------------------------------------------
// related_notes (bidirectional with store)
// ---------------------------------------------------------------------------

func TestHandleRelatedNotes_Bidirectional(t *testing.T) {
	v, _ := setupTestVault(t)
	db := newTestStoreForMCP(t)

	// Build edges: kubernetes-networking -> gitops (outbound)
	//              kubernetes-networking -> notes/aks-thoughts (outbound)
	//              gitops -> kubernetes-networking (inbound to k8s-networking)
	edges := []store.Edge{
		{FromSlug: "kubernetes-networking", ToSlug: "gitops", Type: "wikilink"},
		{FromSlug: "kubernetes-networking", ToSlug: "notes/aks-thoughts", Type: "wikilink"},
		{FromSlug: "gitops", ToSlug: "kubernetes-networking", Type: "wikilink"},
	}
	if err := db.RebuildEdges("wikilink", edges); err != nil {
		t.Fatalf("RebuildEdges: %v", err)
	}

	results, err := HandleRelatedNotes(v, "kubernetes-networking", db)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	bySlug := make(map[string]RelatedEntry)
	for _, r := range results {
		bySlug[r.Slug] = r
	}

	// gitops: outbound (k8s-networking -> gitops) AND inbound (gitops -> k8s-networking) = "both"
	if entry, ok := bySlug["gitops"]; !ok {
		t.Error("expected gitops in results")
	} else {
		if entry.Direction != "both" {
			t.Errorf("gitops direction = %q, want %q", entry.Direction, "both")
		}
		if !entry.Exists {
			t.Error("gitops should exist")
		}
	}

	// notes/aks-thoughts: outbound only
	if entry, ok := bySlug["notes/aks-thoughts"]; !ok {
		t.Error("expected notes/aks-thoughts in results")
	} else {
		if entry.Direction != "outbound" {
			t.Errorf("notes/aks-thoughts direction = %q, want %q", entry.Direction, "outbound")
		}
		if !entry.Exists {
			t.Error("notes/aks-thoughts should exist")
		}
	}
}

func TestHandleRelatedNotes_InboundOnly(t *testing.T) {
	v, _ := setupTestVault(t)
	db := newTestStoreForMCP(t)

	// Only inbound: gitops -> kubernetes-networking
	edges := []store.Edge{
		{FromSlug: "gitops", ToSlug: "kubernetes-networking", Type: "wikilink"},
	}
	if err := db.RebuildEdges("wikilink", edges); err != nil {
		t.Fatalf("RebuildEdges: %v", err)
	}

	results, err := HandleRelatedNotes(v, "kubernetes-networking", db)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d: %+v", len(results), results)
	}
	if results[0].Slug != "gitops" {
		t.Errorf("expected slug gitops, got %q", results[0].Slug)
	}
	if results[0].Direction != "inbound" {
		t.Errorf("direction = %q, want %q", results[0].Direction, "inbound")
	}
}

func TestHandleRelatedNotes_NoEdges(t *testing.T) {
	v, _ := setupTestVault(t)
	db := newTestStoreForMCP(t)

	results, err := HandleRelatedNotes(v, "kubernetes-networking", db)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(results) != 0 {
		t.Errorf("expected 0 results, got %d: %+v", len(results), results)
	}
}

func TestHandleRelatedNotes_FallbackWithoutStore(t *testing.T) {
	v, _ := setupTestVault(t)

	// Without store, should fall back to wikilink parsing (forward only).
	results, err := HandleRelatedNotes(v, "kubernetes-networking")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find links from the wiki page content.
	if len(results) < 3 {
		t.Fatalf("expected at least 3 related entries from wikilinks, got %d: %+v", len(results), results)
	}

	// All fallback entries should be "outbound".
	for _, r := range results {
		if r.Direction != "outbound" {
			t.Errorf("fallback entry %q has direction %q, want %q", r.Slug, r.Direction, "outbound")
		}
	}
}

// ---------------------------------------------------------------------------
// vault_overview
// ---------------------------------------------------------------------------

func TestHandleVaultOverview(t *testing.T) {
	t.Run("populated vault", func(t *testing.T) {
		v, _ := setupTestVault(t)
		db := newTestStoreForMCP(t)

		// Add some edges.
		edges := []store.Edge{
			{FromSlug: "kubernetes-networking", ToSlug: "gitops", Type: "wikilink"},
			{FromSlug: "gitops", ToSlug: "kubernetes-networking", Type: "wikilink"},
		}
		if err := db.RebuildEdges("wikilink", edges); err != nil {
			t.Fatalf("RebuildEdges: %v", err)
		}

		overview, err := HandleVaultOverview(v, db)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if overview.WikiCount != 2 {
			t.Errorf("WikiCount = %d, want 2", overview.WikiCount)
		}
		if overview.RawCount != 1 {
			t.Errorf("RawCount = %d, want 1", overview.RawCount)
		}
		if overview.NoteCount != 1 {
			t.Errorf("NoteCount = %d, want 1", overview.NoteCount)
		}
		if overview.EdgeCount != 2 {
			t.Errorf("EdgeCount = %d, want 2", overview.EdgeCount)
		}
		if !overview.HasSoul {
			t.Error("expected HasSoul to be true")
		}
		if overview.LastUpdated != "2024-01-15" {
			t.Errorf("LastUpdated = %q, want %q", overview.LastUpdated, "2024-01-15")
		}

		// Top tags: kubernetes appears in 3 index entries, networking in 1, etc.
		if len(overview.TopTags) == 0 {
			t.Fatal("expected at least one top tag")
		}
		// kubernetes should be the top tag (appears in 3 index entries).
		if overview.TopTags[0] != "kubernetes" {
			t.Errorf("TopTags[0] = %q, want %q", overview.TopTags[0], "kubernetes")
		}
	})

	t.Run("empty vault", func(t *testing.T) {
		dir := t.TempDir()
		v := vault.New(dir)

		overview, err := HandleVaultOverview(v, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if overview.WikiCount != 0 {
			t.Errorf("WikiCount = %d, want 0", overview.WikiCount)
		}
		if overview.RawCount != 0 {
			t.Errorf("RawCount = %d, want 0", overview.RawCount)
		}
		if overview.NoteCount != 0 {
			t.Errorf("NoteCount = %d, want 0", overview.NoteCount)
		}
		if overview.EdgeCount != 0 {
			t.Errorf("EdgeCount = %d, want 0", overview.EdgeCount)
		}
		if overview.HasSoul {
			t.Error("expected HasSoul to be false")
		}
		if len(overview.TopTags) != 0 {
			t.Errorf("expected empty TopTags, got %v", overview.TopTags)
		}
	})

	t.Run("tag counting from index", func(t *testing.T) {
		v, _ := setupTestVault(t)

		overview, err := HandleVaultOverview(v, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		// From testIndexContent:
		// kubernetes appears in: kubernetes-networking, gitops, notes/aks-thoughts = 3 times
		// networking appears in: kubernetes-networking = 1 time
		// cni appears in: kubernetes-networking = 1 time
		// gitops appears in: gitops = 1 time
		// argocd appears in: gitops = 1 time
		// azure appears in: notes/aks-thoughts = 1 time
		expectedTags := map[string]bool{
			"kubernetes": true,
			"networking": true,
			"cni":        true,
			"gitops":     true,
			"argocd":     true,
			"azure":      true,
		}
		for _, tag := range overview.TopTags {
			if !expectedTags[tag] {
				t.Errorf("unexpected tag %q in TopTags", tag)
			}
		}
		if len(overview.TopTags) != 6 {
			t.Errorf("expected 6 top tags, got %d: %v", len(overview.TopTags), overview.TopTags)
		}
	})
}

// --- HandleExpandGraph ---

func newTestStoreForMCP(t *testing.T) *store.Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	s, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestHandleExpandGraph(t *testing.T) {
	db := newTestStoreForMCP(t)

	// Build a small graph: a->b->c, b->d
	edges := []store.Edge{
		{FromSlug: "a", ToSlug: "b", Type: "wikilink"},
		{FromSlug: "b", ToSlug: "c", Type: "wikilink"},
		{FromSlug: "b", ToSlug: "d", Type: "wikilink"},
	}
	if err := db.RebuildEdges("wikilink", edges); err != nil {
		t.Fatalf("RebuildEdges: %v", err)
	}

	result, err := HandleExpandGraph(db, []string{"a"}, 2)
	if err != nil {
		t.Fatalf("HandleExpandGraph: %v", err)
	}
	sort.Strings(result)
	expected := []string{"b", "c", "d"}
	if len(result) != len(expected) {
		t.Fatalf("HandleExpandGraph = %v, want %v", result, expected)
	}
	for i := range expected {
		if result[i] != expected[i] {
			t.Errorf("result[%d] = %q, want %q", i, result[i], expected[i])
		}
	}
}

func TestHandleExpandGraph_DefaultHops(t *testing.T) {
	db := newTestStoreForMCP(t)

	// Build graph: a->b->c->d. With hops=0 defaulting to 2, seed "a"
	// should reach b (hop1) and c (hop2) but NOT d (hop3).
	edges := []store.Edge{
		{FromSlug: "a", ToSlug: "b", Type: "wikilink"},
		{FromSlug: "b", ToSlug: "c", Type: "wikilink"},
		{FromSlug: "c", ToSlug: "d", Type: "wikilink"},
	}
	if err := db.RebuildEdges("wikilink", edges); err != nil {
		t.Fatalf("RebuildEdges: %v", err)
	}

	result, err := HandleExpandGraph(db, []string{"a"}, 0)
	if err != nil {
		t.Fatalf("HandleExpandGraph: %v", err)
	}
	sort.Strings(result)
	expected := []string{"b", "c"}
	if fmt.Sprintf("%v", result) != fmt.Sprintf("%v", expected) {
		t.Errorf("HandleExpandGraph with hops=0 (default 2) = %v, want %v", result, expected)
	}
}

// ---------------------------------------------------------------------------
// HandleSearchIndex — result cap
// ---------------------------------------------------------------------------

// TestHandleSearchIndex_Cap verifies that results are capped at maxSearchResults
// even when more matching entries exist in the index.
func TestHandleSearchIndex_Cap(t *testing.T) {
	dir := t.TempDir()
	v := vault.New(dir)

	// Build an index with maxSearchResults+1 entries that all match "test".
	var sb strings.Builder
	sb.WriteString("# Wiki Index\n\n")
	for i := range maxSearchResults + 1 {
		fmt.Fprintf(&sb, "- [[test-page-%03d]] — Test Page %d [test]\n", i, i)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(sb.String()), 0o644); err != nil {
		t.Fatalf("writing index: %v", err)
	}

	results, err := HandleSearchIndex(v, "test")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != maxSearchResults {
		t.Errorf("expected exactly %d results (cap), got %d", maxSearchResults, len(results))
	}
}

// ---------------------------------------------------------------------------
// HandleSearchIndex — missing index
// ---------------------------------------------------------------------------

// TestHandleSearchIndex_MissingIndex verifies that a vault with no index.md
// treats the missing file as an empty index and returns empty results (not an
// error). This matches vault.ReadIndex's contract: os.IsNotExist → ("", nil).
func TestHandleSearchIndex_MissingIndex(t *testing.T) {
	dir := t.TempDir()
	v := vault.New(dir)

	results, err := HandleSearchIndex(v, "anything")
	if err != nil {
		t.Fatalf("unexpected error for missing index: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("expected empty results for missing index, got %d", len(results))
	}
}

// ---------------------------------------------------------------------------
// termMatchesEntry — helper extraction
// ---------------------------------------------------------------------------

// TestTermMatchesEntry verifies the shared helper that powers both matchesQuery
// (AND semantics) and suggestSlugs (OR semantics). After the helper extraction
// the existing matchesQuery tests must also stay green.
func TestTermMatchesEntry(t *testing.T) {
	entry := &IndexEntry{
		Slug:  "apple-m7-ultra",
		Title: "Apple M7 Ultra Chip",
		Tags:  []string{"apple", "silicon", "chip"},
	}

	t.Run("matches slug substring", func(t *testing.T) {
		if !termMatchesEntry(entry, "apple") {
			t.Error("expected 'apple' to match slug")
		}
	})

	t.Run("matches title substring", func(t *testing.T) {
		if !termMatchesEntry(entry, "ultra") {
			t.Error("expected 'ultra' to match title")
		}
	})

	t.Run("matches tag substring", func(t *testing.T) {
		if !termMatchesEntry(entry, "chip") {
			t.Error("expected 'chip' to match tag")
		}
	})

	t.Run("case insensitive", func(t *testing.T) {
		if !termMatchesEntry(entry, "APPLE") {
			t.Error("expected case-insensitive match for 'APPLE'")
		}
	})

	t.Run("no match returns false", func(t *testing.T) {
		if termMatchesEntry(entry, "zzznothing") {
			t.Error("expected no match for 'zzznothing'")
		}
	})
}

// ---------------------------------------------------------------------------
// suggestSlugs — OR-scored slug suggestions on miss
// ---------------------------------------------------------------------------

// testIndexForSuggestions builds a vault with an index seeded with Apple-M-chip
// entries so we can test suggestion scoring against a realistic slug space.
func testIndexForSuggestions(t *testing.T) *vault.Vault {
	t.Helper()
	dir := t.TempDir()
	v := vault.New(dir)

	indexContent := `# Wiki Index

- [[apple-m7-ultra-komt-in-2028-en-ondersteunt-tot-15t]] — Apple M7 Ultra Komt In 2028 [apple, silicon, m7]
- [[apple-silicon-roadmap]] — Apple Silicon Roadmap [apple, silicon]
- [[kubernetes-networking]] — Kubernetes Networking Deep Dive [kubernetes, networking]
- [[gitops]] — GitOps with ArgoCD [gitops, argocd]
`
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(indexContent), 0o644); err != nil {
		t.Fatalf("writing index: %v", err)
	}
	return v
}

// TestSuggestSlugs_BasicMatch verifies that a guessed slug closely resembling
// existing entries returns those entries as suggestions.
func TestSuggestSlugs_BasicMatch(t *testing.T) {
	v := testIndexForSuggestions(t)

	// "apple-m7" normalizes to ["apple", "m7"] — both terms exist across
	// apple-m7-ultra-... (slug contains both) and apple-silicon-roadmap (slug
	// has "apple").
	suggestions := suggestSlugs(v, "apple-m7")
	if len(suggestions) == 0 {
		t.Fatal("expected at least one suggestion for 'apple-m7'")
	}
	// The ultra slug matches both "apple" and "m7" — must be first.
	if suggestions[0] != "apple-m7-ultra-komt-in-2028-en-ondersteunt-tot-15t" {
		t.Errorf("expected apple-m7-ultra-... as first suggestion, got %q", suggestions[0])
	}
	// apple-silicon-roadmap matches "apple" — should also appear.
	found := false
	for _, s := range suggestions {
		if s == "apple-silicon-roadmap" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected apple-silicon-roadmap in suggestions, got %v", suggestions)
	}
}

// TestSuggestSlugs_PartialMiss verifies OR semantics: a dead term ("chip") does
// not eliminate entries that match the other terms. This is the key difference
// from search_wiki's AND semantics.
func TestSuggestSlugs_PartialMiss(t *testing.T) {
	v := testIndexForSuggestions(t)

	// "apple-m7-chip" normalizes to ["apple", "m7", "chip"].
	// "chip" matches no entry, but "apple" and "m7" do — OR semantics must
	// still return suggestions.
	suggestions := suggestSlugs(v, "apple-m7-chip")
	if len(suggestions) == 0 {
		t.Fatal("expected suggestions for 'apple-m7-chip' despite dead term 'chip'")
	}
	if suggestions[0] != "apple-m7-ultra-komt-in-2028-en-ondersteunt-tot-15t" {
		t.Errorf("expected apple-m7-ultra-... as first suggestion, got %q", suggestions[0])
	}
}

// TestSuggestSlugs_Ranking verifies that entries matching more terms rank above
// entries matching fewer terms.
func TestSuggestSlugs_Ranking(t *testing.T) {
	v := testIndexForSuggestions(t)

	// "apple m7" → ultra slug scores 2 (apple + m7 both in slug/tags),
	// silicon-roadmap scores 1 (apple only). Ultra must rank first.
	suggestions := suggestSlugs(v, "apple-m7")
	if len(suggestions) < 2 {
		t.Fatalf("expected at least 2 suggestions, got %d: %v", len(suggestions), suggestions)
	}
	if suggestions[0] != "apple-m7-ultra-komt-in-2028-en-ondersteunt-tot-15t" {
		t.Errorf("2-term match should outrank 1-term match; first suggestion = %q", suggestions[0])
	}
}

// TestSuggestSlugs_Cap verifies that at most maxSlugSuggestions (5) slugs are
// returned even when more than 5 entries score ≥ 1.
func TestSuggestSlugs_Cap(t *testing.T) {
	dir := t.TempDir()
	v := vault.New(dir)

	// 8 entries all containing "golang".
	var sb strings.Builder
	sb.WriteString("# Wiki Index\n\n")
	for i := range 8 {
		fmt.Fprintf(&sb, "- [[golang-tip-%02d]] — Golang Tip %d [golang]\n", i, i)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(sb.String()), 0o644); err != nil {
		t.Fatalf("writing index: %v", err)
	}

	suggestions := suggestSlugs(v, "golang")
	if len(suggestions) != maxSlugSuggestions {
		t.Errorf("expected exactly %d suggestions (cap), got %d: %v", maxSlugSuggestions, len(suggestions), suggestions)
	}
}

// TestSuggestSlugs_NoMatch verifies that when no entry scores ≥ 1, the
// function returns nil (so the caller leaves the error message unchanged).
func TestSuggestSlugs_NoMatch(t *testing.T) {
	v := testIndexForSuggestions(t)

	suggestions := suggestSlugs(v, "zzznomatch-xyzzy")
	if len(suggestions) != 0 {
		t.Errorf("expected no suggestions for unrecognised input, got %v", suggestions)
	}
}

// TestSuggestSlugs_EmptyInput verifies that an empty or whitespace-only input
// produces zero terms after normalisation and therefore no suggestions.
func TestSuggestSlugs_EmptyInput(t *testing.T) {
	v := testIndexForSuggestions(t)

	for _, input := range []string{"", "   ", "-", "---"} {
		suggestions := suggestSlugs(v, input)
		if len(suggestions) != 0 {
			t.Errorf("suggestSlugs(%q): expected no suggestions, got %v", input, suggestions)
		}
	}
}

// TestSuggestSlugs_MissingIndex verifies that when the index is missing or
// empty, suggestSlugs returns nil without panicking.
func TestSuggestSlugs_MissingIndex(t *testing.T) {
	dir := t.TempDir()
	v := vault.New(dir) // no index.md written

	suggestions := suggestSlugs(v, "apple-m7")
	if len(suggestions) != 0 {
		t.Errorf("expected no suggestions for missing index, got %v", suggestions)
	}
}

// ---------------------------------------------------------------------------
// HandleReadWiki — not-found error includes suggestions
// ---------------------------------------------------------------------------

// TestHandleReadWiki_NotFoundIncludesSuggestions verifies that when a slug
// does not exist, the error message includes a "similar pages:" clause listing
// close matches from the index.
func TestHandleReadWiki_NotFoundIncludesSuggestions(t *testing.T) {
	v := testIndexForSuggestions(t)

	_, err := HandleReadWiki(v, "apple-m7")
	if err == nil {
		t.Fatal("expected error for non-existent slug 'apple-m7'")
	}
	msg := err.Error()
	if !strings.Contains(msg, "similar pages:") {
		t.Errorf("error message missing 'similar pages:' clause; got: %q", msg)
	}
	if !strings.Contains(msg, "apple-m7-ultra-komt-in-2028-en-ondersteunt-tot-15t") {
		t.Errorf("error message missing expected suggestion; got: %q", msg)
	}
	if !strings.Contains(msg, "use search_wiki for broader discovery") {
		t.Errorf("error message missing discovery hint; got: %q", msg)
	}
}

// TestHandleReadWiki_NoSuggestionsWhenNoMatch verifies that when no entry
// scores ≥ 1, the error message is byte-identical to the current behavior
// (no "similar pages:" clause appended).
func TestHandleReadWiki_NoSuggestionsWhenNoMatch(t *testing.T) {
	v := testIndexForSuggestions(t)

	_, err := HandleReadWiki(v, "zzznomatch-xyzzy")
	if err == nil {
		t.Fatal("expected error for non-existent slug")
	}
	msg := err.Error()
	if strings.Contains(msg, "similar pages:") {
		t.Errorf("error message must not contain 'similar pages:' when no entries score; got: %q", msg)
	}
}

// TestHandleReadWiki_HappyPathUnchanged verifies the success path is not
// affected by the suggestion logic.
func TestHandleReadWiki_HappyPathUnchanged(t *testing.T) {
	v, _ := setupTestVault(t)
	content, err := HandleReadWiki(v, "kubernetes-networking")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if content != testWikiKubernetesNetworking {
		t.Error("content mismatch on happy path")
	}
}

// ---------------------------------------------------------------------------
// HandleRelatedNotes — not-found error includes suggestions
// ---------------------------------------------------------------------------

// TestHandleRelatedNotes_NotFoundIncludesSuggestions verifies that when a slug
// does not exist, the error from HandleRelatedNotes includes "similar pages:".
func TestHandleRelatedNotes_NotFoundIncludesSuggestions(t *testing.T) {
	v := testIndexForSuggestions(t)

	_, err := HandleRelatedNotes(v, "apple-m7")
	if err == nil {
		t.Fatal("expected error for non-existent slug 'apple-m7'")
	}
	msg := err.Error()
	if !strings.Contains(msg, "similar pages:") {
		t.Errorf("error message missing 'similar pages:' clause; got: %q", msg)
	}
	if !strings.Contains(msg, "apple-m7-ultra-komt-in-2028-en-ondersteunt-tot-15t") {
		t.Errorf("error message missing expected suggestion; got: %q", msg)
	}
}

// TestHandleRelatedNotes_NoSuggestionsWhenNoMatch verifies that when no entry
// scores ≥ 1, the error message has no "similar pages:" clause.
func TestHandleRelatedNotes_NoSuggestionsWhenNoMatch(t *testing.T) {
	v := testIndexForSuggestions(t)

	_, err := HandleRelatedNotes(v, "zzznomatch-xyzzy")
	if err == nil {
		t.Fatal("expected error for non-existent slug")
	}
	msg := err.Error()
	if strings.Contains(msg, "similar pages:") {
		t.Errorf("error message must not contain 'similar pages:' when no entries score; got: %q", msg)
	}
}

// TestIssue124_ReadSlugTraversalRejected: read_wiki and related_notes must
// reject a slug that leaves wiki/, and read_note a path that leaves notes/
// after cleaning — no content from other vault files may leak.
func TestIssue124_ReadSlugTraversalRejected(t *testing.T) {
	v, dir := setupTestVault(t)
	if err := os.WriteFile(filepath.Join(dir, "inbox.md"), []byte("# Inbox\n\nprivate inbox content\n"), 0o644); err != nil {
		t.Fatalf("writing inbox.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test.db"), []byte("SQLite format 3\x00 not a note"), 0o644); err != nil {
		t.Fatalf("writing test.db: %v", err)
	}

	// wantSlugErr pins the expected error to validateWikiSlug's own output,
	// so these assertions fail if the handler stops calling the validator
	// (e.g. the fix is reverted) even though no file happens to exist at
	// the resolved path and an unrelated "not found" error would otherwise
	// make the test pass regardless.
	wantSlugErr := validateWikiSlug("../inbox")
	if wantSlugErr == nil {
		t.Fatal("validateWikiSlug(\"../inbox\") returned nil; test assumptions are stale")
	}

	t.Run("read_wiki ../inbox", func(t *testing.T) {
		content, err := HandleReadWiki(v, "../inbox")
		if err == nil {
			t.Fatal("expected error for slug leaving wiki/")
		}
		if content != "" {
			t.Errorf("expected no content, got %q", content)
		}
		if err.Error() != wantSlugErr.Error() {
			t.Errorf("error = %q, want validateWikiSlug's error %q", err.Error(), wantSlugErr.Error())
		}
		if !strings.Contains(err.Error(), `"../inbox"`) {
			t.Errorf("error %q does not name the rejected slug", err.Error())
		}
	})

	t.Run("related_notes ../inbox", func(t *testing.T) {
		results, err := HandleRelatedNotes(v, "../inbox")
		if err == nil {
			t.Fatal("expected error for slug leaving wiki/")
		}
		if len(results) != 0 {
			t.Errorf("expected no results, got %+v", results)
		}
		if err.Error() != wantSlugErr.Error() {
			t.Errorf("error = %q, want validateWikiSlug's error %q", err.Error(), wantSlugErr.Error())
		}
		if !strings.Contains(err.Error(), `"../inbox"`) {
			t.Errorf("error %q does not name the rejected slug", err.Error())
		}
	})

	t.Run("related_notes empty slug", func(t *testing.T) {
		wantErr := validateWikiSlug("")
		if wantErr == nil {
			t.Fatal("validateWikiSlug(\"\") returned nil; test assumptions are stale")
		}

		results, err := HandleRelatedNotes(v, "")
		if err == nil {
			t.Fatal("expected error for empty slug")
		}
		if len(results) != 0 {
			t.Errorf("expected no results, got %+v", results)
		}
		if err.Error() != wantErr.Error() {
			t.Errorf("error = %q, want validateWikiSlug's error %q", err.Error(), wantErr.Error())
		}
		if !strings.Contains(err.Error(), `""`) {
			t.Errorf("error %q does not name the rejected slug", err.Error())
		}
	})

	t.Run("read_note notes/../test.db", func(t *testing.T) {
		path := "notes/../test.db"
		content, err := HandleReadNote(v, path)
		if err == nil {
			t.Fatal("expected error for path leaving notes/")
		}
		if content != "" {
			t.Errorf("expected no content, got %q", content)
		}
		wantErr := fmt.Sprintf("path must start with notes/, got %q", path)
		if err.Error() != wantErr {
			t.Errorf("error = %q, want %q", err.Error(), wantErr)
		}
	})
}

// TestValidateWikiSlug exercises validateWikiSlug directly: empty slugs,
// path separators (forward and backward slash), and ".." segments must all
// be rejected with an error naming the offending slug; a plain, dotted, or
// hyphenated/underscored slug must be accepted (issue #124).
func TestValidateWikiSlug(t *testing.T) {
	tests := []struct {
		name string
		slug string
	}{
		{"empty", ""},
		{"forward slash", "a/b"},
		{"backslash", `a\b`},
		{"bare dotdot", ".."},
		{"leading dotdot with slash", "../x"},
		{"dotdot inside name", "a..b"},
	}
	for _, tt := range tests {
		t.Run("rejects "+tt.name, func(t *testing.T) {
			err := validateWikiSlug(tt.slug)
			if err == nil {
				t.Fatalf("validateWikiSlug(%q) = nil, want error", tt.slug)
			}
			wantQuoted := fmt.Sprintf("%q", tt.slug)
			if !strings.Contains(err.Error(), wantQuoted) {
				t.Errorf("error %q does not contain quoted slug %s", err.Error(), wantQuoted)
			}
		})
	}

	accepted := []string{"foo", "foo-bar_2", "foo.bar"}
	for _, slug := range accepted {
		t.Run("accepts "+slug, func(t *testing.T) {
			if err := validateWikiSlug(slug); err != nil {
				t.Errorf("validateWikiSlug(%q) = %v, want nil", slug, err)
			}
		})
	}

	t.Run("HandleReadWiki rejects empty slug", func(t *testing.T) {
		v, _ := setupTestVault(t)
		wantErr := validateWikiSlug("")
		_, err := HandleReadWiki(v, "")
		if err == nil {
			t.Fatal("expected error for empty slug")
		}
		if wantErr == nil || err.Error() != wantErr.Error() {
			t.Errorf("error = %v, want validateWikiSlug's error %v", err, wantErr)
		}
	})
}
