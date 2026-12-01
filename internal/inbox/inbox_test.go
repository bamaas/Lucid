package inbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// unquoteYAMLDoubleQuoted reverses vault.QuoteYAMLValue's escaping for a
// double-quoted scalar (strip the outer quotes, then undo the quote and
// backslash escaping in the opposite order they were applied), so a test can
// assert on the real reason text instead of its YAML-escaped form.
func unquoteYAMLDoubleQuoted(t *testing.T, v string) string {
	t.Helper()
	if len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
		t.Fatalf("expected a double-quoted value, got %q", v)
	}
	inner := v[1 : len(v)-1]
	inner = strings.ReplaceAll(inner, `\"`, `"`)
	inner = strings.ReplaceAll(inner, `\\`, `\`)
	return inner
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
}

func mustWriteFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func TestScan_EmptyDir(t *testing.T) {
	dir := t.TempDir()
	mustMkdir(t, filepath.Join(dir, "inbox"))

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected 0 items, got %d", len(items))
	}
}

func TestScan_NoInboxDir(t *testing.T) {
	dir := t.TempDir()

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected 0 items, got %d", len(items))
	}
}

func TestScan_URLOnly(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	mustWriteFile(t, filepath.Join(inboxDir, "article.md"), []byte("https://example.com/article\n"))

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
	if items[0].URL != "https://example.com/article" {
		t.Errorf("expected URL https://example.com/article, got %q", items[0].URL)
	}
	if items[0].Title != "article" {
		t.Errorf("expected title 'article', got %q", items[0].Title)
	}
	if len(items[0].Tags) != 0 {
		t.Errorf("expected no tags, got %v", items[0].Tags)
	}
}

func TestScan_WithFrontmatter(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)

	content := `---
title: "My Article"
tags:
  - golang
  - testing
---
https://example.com/article
`
	mustWriteFile(t, filepath.Join(inboxDir, "my-article.md"), []byte(content))

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
	if items[0].URL != "https://example.com/article" {
		t.Errorf("expected URL https://example.com/article, got %q", items[0].URL)
	}
	if items[0].Title != "My Article" {
		t.Errorf("expected title 'My Article', got %q", items[0].Title)
	}
	if len(items[0].Tags) != 2 || items[0].Tags[0] != "golang" || items[0].Tags[1] != "testing" {
		t.Errorf("expected tags [golang, testing], got %v", items[0].Tags)
	}
}

func TestScan_InlineTagsArray(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)

	content := `---
title: "Test"
tags: [go, web]
---
https://example.com/test
`
	mustWriteFile(t, filepath.Join(inboxDir, "test.md"), []byte(content))

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
	if len(items[0].Tags) != 2 || items[0].Tags[0] != "go" || items[0].Tags[1] != "web" {
		t.Errorf("expected tags [go, web], got %v", items[0].Tags)
	}
}

func TestScan_MultipleFiles(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	mustWriteFile(t, filepath.Join(inboxDir, "a.md"), []byte("https://example.com/a\n"))
	mustWriteFile(t, filepath.Join(inboxDir, "b.md"), []byte("https://example.com/b\n"))

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
}

func TestScan_IgnoresNonMdFiles(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	mustWriteFile(t, filepath.Join(inboxDir, "note.txt"), []byte("https://example.com/a\n"))
	mustWriteFile(t, filepath.Join(inboxDir, "data.json"), []byte(`{"url":"x"}`))
	mustWriteFile(t, filepath.Join(inboxDir, "valid.md"), []byte("https://example.com/b\n"))

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
}

func TestScan_IgnoresSubdirectories(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	subDir := filepath.Join(inboxDir, "subdir")
	mustMkdir(t, subDir)
	mustWriteFile(t, filepath.Join(subDir, "nested.md"), []byte("https://example.com/nested\n"))
	mustWriteFile(t, filepath.Join(inboxDir, "top.md"), []byte("https://example.com/top\n"))

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 item (top-level only), got %d", len(items))
	}
	if items[0].URL != "https://example.com/top" {
		t.Errorf("expected top-level URL, got %q", items[0].URL)
	}
}

func TestScan_SkipsEmptyFile(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	mustWriteFile(t, filepath.Join(inboxDir, "empty.md"), []byte(""))
	mustWriteFile(t, filepath.Join(inboxDir, "whitespace.md"), []byte("   \n\n  "))

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected 0 items, got %d", len(items))
	}
}

func TestScan_SkipsNoURL(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	mustWriteFile(t, filepath.Join(inboxDir, "nourl.md"), []byte("just some text\nno url here\n"))

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected 0 items, got %d", len(items))
	}
}

func TestScan_TitleFallbackToFilename(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	mustWriteFile(t, filepath.Join(inboxDir, "my-great-article.md"), []byte("https://example.com/article\n"))

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
	if items[0].Title != "my-great-article" {
		t.Errorf("expected title 'my-great-article', got %q", items[0].Title)
	}
}

func TestDelete_RemovesFile(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "test.md")
	mustWriteFile(t, filePath, []byte("content"))

	err := Delete(filePath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if _, err := os.Stat(filePath); !os.IsNotExist(err) {
		t.Error("expected file to be deleted")
	}
}

func TestDelete_NonexistentFile(t *testing.T) {
	err := Delete("/nonexistent/path/file.md")
	if err != nil {
		t.Fatalf("expected no error for nonexistent file, got: %v", err)
	}
}

func TestScan_ParsesAttempts(t *testing.T) {
	tests := []struct {
		name   string
		fmLine string
		want   int
	}{
		{"missing attempts key", "", 0},
		{"valid attempts", "attempts: 3\n", 3},
		{"non-integer attempts", "attempts: x\n", 0},
		{"negative attempts", "attempts: -1\n", 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			inboxDir := filepath.Join(dir, "inbox")
			mustMkdir(t, inboxDir)

			content := "---\n" + tt.fmLine + "---\nhttps://example.com/article\n"
			mustWriteFile(t, filepath.Join(inboxDir, "article.md"), []byte(content))

			items, err := Scan(dir)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(items) != 1 {
				t.Fatalf("expected 1 item, got %d", len(items))
			}
			if items[0].Attempts != tt.want {
				t.Errorf("expected Attempts %d, got %d", tt.want, items[0].Attempts)
			}
		})
	}
}

func TestScan_IndentedAttemptsKeyIgnored(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)

	content := "---\n" +
		"nested:\n" +
		"  attempts: 99\n" +
		"---\n" +
		"https://example.com/article\n"
	mustWriteFile(t, filepath.Join(inboxDir, "article.md"), []byte(content))

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
	if items[0].Attempts != 0 {
		t.Errorf("expected indented attempts: to be ignored, got %d", items[0].Attempts)
	}
}

func TestScan_IgnoresFailedDir(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	failedDir := filepath.Join(inboxDir, "failed")
	mustMkdir(t, failedDir)
	mustWriteFile(t, filepath.Join(failedDir, "x.md"), []byte("https://example.com/parked\n"))

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected Scan to ignore inbox/failed/, got %d items", len(items))
	}

	next, err := ScanNext(dir, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if next != nil {
		t.Fatalf("expected ScanNext to ignore inbox/failed/, got %+v", next)
	}
}

func TestRecordFailure_NoFrontmatter(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	path := filepath.Join(inboxDir, "article.md")
	mustWriteFile(t, path, []byte("https://example.com/article\n"))

	reason := "jina returned 500 for https://example.com/article"
	attempts, err := RecordFailure(path, reason)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if attempts != 1 {
		t.Errorf("expected attempts 1, got %d", attempts)
	}

	content := string(mustReadFile(t, path))
	want := "---\n" +
		"attempts: 1\n" +
		`last_error: "jina returned 500 for https://example.com/article"` + "\n" +
		"---\n\n" +
		"https://example.com/article\n"
	if content != want {
		t.Errorf("expected exact rewritten content\ngot:  %q\nwant: %q", content, want)
	}

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
	if items[0].Title != "article" {
		t.Errorf("expected title 'article', got %q", items[0].Title)
	}
	if items[0].Attempts != 1 {
		t.Errorf("expected Attempts 1, got %d", items[0].Attempts)
	}
}

func TestRecordFailure_PreservesTitleTagsAndURL(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	path := filepath.Join(inboxDir, "article.md")
	// raindrop.formatInboxFile is unexported, so it can't be reused from
	// this package without an import cycle risk; this hand-written fixture
	// mirrors its exact output shape (frontmatter + blank line + URL body)
	// instead, with a second body line to exercise byte-for-byte
	// preservation (ADR-032 section 4.3), not just a single-line URL.
	original := "---\n" +
		"title: \"My Article\"\n" +
		"tags:\n" +
		"  - golang\n" +
		"  - testing\n" +
		"---\n" +
		"https://example.com/article\n\n" +
		"Second line of body, kept byte-for-byte.\n"
	mustWriteFile(t, path, []byte(original))

	before, err := Scan(dir)
	if err != nil {
		t.Fatalf("Scan (before): %v", err)
	}
	if len(before) != 1 {
		t.Fatalf("expected 1 item before RecordFailure, got %d", len(before))
	}

	if _, err := RecordFailure(path, "boom"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	content := string(mustReadFile(t, path))
	if !strings.Contains(content, `title: "My Article"`) {
		t.Errorf("expected title to survive, got %q", content)
	}
	if !strings.Contains(content, "  - golang") || !strings.Contains(content, "  - testing") {
		t.Errorf("expected tags to survive, got %q", content)
	}
	if !strings.Contains(content, "attempts: 1") {
		t.Errorf("expected attempts: 1, got %q", content)
	}

	wantBodySuffix := "\nhttps://example.com/article\n\n" +
		"Second line of body, kept byte-for-byte.\n"
	if !strings.HasSuffix(content, wantBodySuffix) {
		t.Errorf("expected URL body to survive byte-for-byte, got %q", content)
	}

	// Exact full content, not just substrings: attempts/last_error must be
	// APPENDED as the last frontmatter lines (spec §4.3), not prepended
	// ahead of the preserved title/tags.
	wantExact := "---\n" +
		"title: \"My Article\"\n" +
		"tags:\n" +
		"  - golang\n" +
		"  - testing\n" +
		"attempts: 1\n" +
		"last_error: boom\n" +
		"---\n" +
		"https://example.com/article\n\n" +
		"Second line of body, kept byte-for-byte.\n"
	if content != wantExact {
		t.Errorf("expected exact rewritten content\ngot:  %q\nwant: %q", content, wantExact)
	}

	after, err := Scan(dir)
	if err != nil {
		t.Fatalf("Scan (after): %v", err)
	}
	if len(after) != 1 {
		t.Fatalf("expected 1 item after RecordFailure, got %d", len(after))
	}
	if after[0].URL != before[0].URL {
		t.Errorf("expected URL unchanged, got %q, want %q", after[0].URL, before[0].URL)
	}
	if after[0].Title != before[0].Title {
		t.Errorf("expected Title unchanged, got %q, want %q", after[0].Title, before[0].Title)
	}
	if len(after[0].Tags) != len(before[0].Tags) {
		t.Fatalf("expected Tags unchanged, got %v, want %v", after[0].Tags, before[0].Tags)
	}
	for i := range before[0].Tags {
		if after[0].Tags[i] != before[0].Tags[i] {
			t.Errorf("expected Tags unchanged at %d, got %q, want %q", i, after[0].Tags[i], before[0].Tags[i])
		}
	}
	if before[0].Attempts != 0 {
		t.Errorf("expected Attempts 0 before RecordFailure, got %d", before[0].Attempts)
	}
	if after[0].Attempts != 1 {
		t.Errorf("expected Attempts 1 after RecordFailure, got %d", after[0].Attempts)
	}
}

// TestRecordFailure_IndentedKeySurvivesRewrite pins that RecordFailure's own
// rewrite (not just parseAttempts, pinned separately by
// TestScan_IndentedAttemptsKeyIgnored) leaves an indented/nested "attempts:"
// line untouched, while still appending its own top-level attempts: key.
func TestRecordFailure_IndentedKeySurvivesRewrite(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	path := filepath.Join(inboxDir, "article.md")
	original := "---\n" +
		"nested:\n" +
		"  attempts: 99\n" +
		"---\n" +
		"https://example.com/article\n"
	mustWriteFile(t, path, []byte(original))

	attempts, err := RecordFailure(path, "boom")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if attempts != 1 {
		t.Errorf("expected attempts 1 (indented attempts: is not a top-level key), got %d", attempts)
	}

	content := string(mustReadFile(t, path))
	wantExact := "---\n" +
		"nested:\n" +
		"  attempts: 99\n" +
		"attempts: 1\n" +
		"last_error: boom\n" +
		"---\n" +
		"https://example.com/article\n"
	if content != wantExact {
		t.Errorf("expected exact rewritten content\ngot:  %q\nwant: %q", content, wantExact)
	}

	if strings.Count(content, "attempts:") != 2 {
		t.Errorf("expected exactly 2 'attempts:' occurrences (the untouched nested one and the new top-level one), got %q", content)
	}
}

func TestRecordFailure_IncrementsAndReplaces(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	path := filepath.Join(inboxDir, "article.md")
	original := "---\n" +
		"attempts: 3\n" +
		"last_error: \"old error\"\n" +
		"---\n" +
		"https://example.com/article\n"
	mustWriteFile(t, path, []byte(original))

	before, err := Scan(dir)
	if err != nil {
		t.Fatalf("Scan (before): %v", err)
	}
	if len(before) != 1 {
		t.Fatalf("expected 1 item before RecordFailure, got %d", len(before))
	}
	if before[0].Attempts != 3 {
		t.Fatalf("expected Attempts 3 before RecordFailure, got %d", before[0].Attempts)
	}

	attempts, err := RecordFailure(path, "new error")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if attempts != 4 {
		t.Errorf("expected attempts 4, got %d", attempts)
	}

	content := string(mustReadFile(t, path))
	if strings.Count(content, "attempts:") != 1 {
		t.Errorf("expected exactly one attempts: key, got %q", content)
	}
	if strings.Count(content, "last_error:") != 1 {
		t.Errorf("expected exactly one last_error: key, got %q", content)
	}
	if !strings.Contains(content, "attempts: 4") {
		t.Errorf("expected attempts: 4, got %q", content)
	}
	if strings.Contains(content, "old error") {
		t.Errorf("expected old last_error to be replaced, got %q", content)
	}
	if !strings.Contains(content, "new error") {
		t.Errorf("expected new last_error, got %q", content)
	}

	after, err := Scan(dir)
	if err != nil {
		t.Fatalf("Scan (after): %v", err)
	}
	if len(after) != 1 {
		t.Fatalf("expected 1 item after RecordFailure, got %d", len(after))
	}
	if after[0].URL != before[0].URL {
		t.Errorf("expected URL unchanged, got %q, want %q", after[0].URL, before[0].URL)
	}
	if after[0].Attempts != 4 {
		t.Errorf("expected Attempts 4 after RecordFailure, got %d", after[0].Attempts)
	}
}

func TestRecordFailure_SingleLineTruncatedQuoted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "article.md")
	mustWriteFile(t, path, []byte("https://example.com/article\n"))

	originalReason := "line one\nline two: with a colon\r\nline three \"quoted\" " + strings.Repeat("x", 400)

	if _, err := RecordFailure(path, originalReason); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	content := string(mustReadFile(t, path))

	lines := strings.Split(content, "\n")
	var lastErrorLine string
	for _, l := range lines {
		if strings.HasPrefix(l, "last_error:") {
			lastErrorLine = l
		}
	}
	if lastErrorLine == "" {
		t.Fatalf("expected a last_error line, got %q", content)
	}
	if strings.Contains(content, "\nline two") || strings.Contains(content, "\nline three") {
		t.Errorf("expected last_error to be a single line, got %q", content)
	}
	value := strings.TrimPrefix(lastErrorLine, "last_error: ")
	if !strings.HasPrefix(value, `"`) || !strings.HasSuffix(value, `"`) {
		t.Errorf("expected last_error to be double-quoted, got %q", value)
	}

	// The embedded "quoted" substring must survive truncation (it occurs
	// well before rune 300) and be escaped for safe YAML embedding.
	wantEscaped := `\"quoted\"`
	if !strings.Contains(value, wantEscaped) {
		t.Errorf("expected embedded quotes to be escaped as %s in the YAML output, got %q", wantEscaped, value)
	}

	unquoted := unquoteYAMLDoubleQuoted(t, value)
	if !strings.HasSuffix(unquoted, "…") {
		t.Errorf("expected truncation marker for a long reason, got %q", unquoted)
	}
	// Pin the spec's literal rune cap (ADR-032 / plan section 4.3: "truncated
	// to at most 300 runes"), not just the production constant's current
	// value, so a change to the constant itself is caught here too.
	if maxLastErrorRunes != 300 {
		t.Fatalf("expected maxLastErrorRunes to be the spec's literal 300, got %d", maxLastErrorRunes)
	}
	// maxLastErrorRunes (300) kept runes, plus one ellipsis rune appended.
	if gotRunes := utf8.RuneCountInString(unquoted); gotRunes != maxLastErrorRunes+1 {
		t.Errorf("expected truncated value to be exactly %d runes (%d + ellipsis), got %d: %q",
			maxLastErrorRunes+1, maxLastErrorRunes, gotRunes, unquoted)
	}

	t.Run("reason of exactly maxLastErrorRunes round-trips without truncation", func(t *testing.T) {
		boundaryDir := t.TempDir()
		boundaryPath := filepath.Join(boundaryDir, "article.md")
		mustWriteFile(t, boundaryPath, []byte("https://example.com/article\n"))

		// A trailing colon forces vault.QuoteYAMLValue to quote the value
		// (a run of plain letters would be left unquoted and the later
		// isQuoted/double-quote assertions below would misfire).
		boundaryReason := strings.Repeat("x", maxLastErrorRunes-1) + ":"
		if _, err := RecordFailure(boundaryPath, boundaryReason); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		boundaryContent := string(mustReadFile(t, boundaryPath))
		var boundaryLastErrorLine string
		for _, l := range strings.Split(boundaryContent, "\n") {
			if strings.HasPrefix(l, "last_error:") {
				boundaryLastErrorLine = l
			}
		}
		if boundaryLastErrorLine == "" {
			t.Fatalf("expected a last_error line, got %q", boundaryContent)
		}
		boundaryValue := strings.TrimPrefix(boundaryLastErrorLine, "last_error: ")
		if strings.Contains(boundaryValue, "…") {
			t.Errorf("expected no truncation marker at exactly maxLastErrorRunes, got %q", boundaryValue)
		}
		gotBoundary := unquoteYAMLDoubleQuoted(t, boundaryValue)
		if gotBoundary != boundaryReason {
			t.Errorf("expected a reason of exactly maxLastErrorRunes to round-trip exactly, got %q, want %q", gotBoundary, boundaryReason)
		}
	})

	t.Run("short reason round-trips without truncation", func(t *testing.T) {
		shortDir := t.TempDir()
		shortPath := filepath.Join(shortDir, "article.md")
		mustWriteFile(t, shortPath, []byte("https://example.com/article\n"))

		shortReason := "jina returned 500 for https://example.com/article"
		if utf8.RuneCountInString(shortReason) >= maxLastErrorRunes {
			t.Fatalf("test fixture bug: shortReason is not under maxLastErrorRunes")
		}
		if _, err := RecordFailure(shortPath, shortReason); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		shortContent := string(mustReadFile(t, shortPath))
		var shortLastErrorLine string
		for _, l := range strings.Split(shortContent, "\n") {
			if strings.HasPrefix(l, "last_error:") {
				shortLastErrorLine = l
			}
		}
		if shortLastErrorLine == "" {
			t.Fatalf("expected a last_error line, got %q", shortContent)
		}
		shortValue := strings.TrimPrefix(shortLastErrorLine, "last_error: ")
		if strings.Contains(shortValue, "…") {
			t.Errorf("expected no truncation marker for a short reason, got %q", shortValue)
		}
		gotReason := unquoteYAMLDoubleQuoted(t, shortValue)
		if gotReason != shortReason {
			t.Errorf("expected short reason to round-trip exactly, got %q, want %q", gotReason, shortReason)
		}
	})
}

func TestRecordFailure_InvalidAttemptsTreatedAsZero(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "article.md")
	original := "---\n" +
		"attempts: banana\n" +
		"---\n" +
		"https://example.com/article\n"
	mustWriteFile(t, path, []byte(original))

	attempts, err := RecordFailure(path, "boom")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if attempts != 1 {
		t.Errorf("expected invalid attempts to be treated as 0 then incremented to 1, got %d", attempts)
	}

	content := string(mustReadFile(t, path))
	if !strings.Contains(content, "attempts: 1") {
		t.Errorf("expected attempts: 1 in rewritten content, got %q", content)
	}
	if strings.Contains(content, "banana") {
		t.Errorf("expected literal 'banana' to be gone, got %q", content)
	}
}

func TestRecordFailure_CRLF(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	path := filepath.Join(inboxDir, "article.md")
	original := "---\r\ntitle: \"CRLF Article\"\r\n---\r\nhttps://example.com/article\r\n"
	mustWriteFile(t, path, []byte(original))

	attempts, err := RecordFailure(path, "boom")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if attempts != 1 {
		t.Errorf("expected attempts 1, got %d", attempts)
	}

	content := string(mustReadFile(t, path))
	if strings.Contains(content, "\r") {
		t.Errorf("expected CRLF to be normalised to LF, got %q", content)
	}
	if !strings.Contains(content, "https://example.com/article") {
		t.Errorf("expected URL to survive, got %q", content)
	}

	items, err := Scan(dir)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
	if items[0].Title != "CRLF Article" {
		t.Errorf("expected title 'CRLF Article' to survive, got %q", items[0].Title)
	}
	if items[0].Attempts != 1 {
		t.Errorf("expected Attempts 1, got %d", items[0].Attempts)
	}
}

func TestRecordFailure_NonexistentFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "does-not-exist.md")

	if _, err := RecordFailure(path, "boom"); err == nil {
		t.Fatal("expected an error for a nonexistent file")
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Error("expected RecordFailure not to create a file on error")
	}
}

func TestRecordFailure_MalformedFrontmatterNoClosingFence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "article.md")
	// An opening --- with no closing --- is malformed. rewriteFrontmatter
	// treats this the same as "no frontmatter" rather than guessing where a
	// closing fence was intended, per its own comment.
	original := "---\ntitle: \"Broken\"\nhttps://example.com/article\n"
	mustWriteFile(t, path, []byte(original))

	attempts, err := RecordFailure(path, "boom")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if attempts != 1 {
		t.Errorf("expected attempts 1 (malformed frontmatter treated as absent), got %d", attempts)
	}

	content := string(mustReadFile(t, path))
	want := "---\nattempts: 1\nlast_error: boom\n---\n\n" + original
	if content != want {
		t.Errorf("expected malformed frontmatter kept unchanged below a new block\ngot:  %q\nwant: %q", content, want)
	}
}

func TestMoveToFailed_TargetDirBlockedByFile(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	// A plain file sitting where the "failed" directory needs to be
	// created makes MkdirAll fail.
	mustWriteFile(t, filepath.Join(inboxDir, "failed"), []byte("not a directory"))

	path := filepath.Join(inboxDir, "article.md")
	mustWriteFile(t, path, []byte("https://example.com/article\n"))

	if _, err := MoveToFailed(path); err == nil {
		t.Fatal("expected an error when inbox/failed can't be created")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("expected the original file to remain in place after a failed move, got %v", err)
	}
}

func TestMoveToFailed_CreatesDir(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	path := filepath.Join(inboxDir, "article.md")
	mustWriteFile(t, path, []byte("https://example.com/article\n"))

	newPath, err := MoveToFailed(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	wantPath := filepath.Join(inboxDir, "failed", "article.md")
	if newPath != wantPath {
		t.Errorf("expected new path %q, got %q", wantPath, newPath)
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Errorf("expected file at %q, got error: %v", wantPath, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("expected original path to no longer exist")
	}
}

func TestMoveToFailed_NameCollision(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	failedDir := filepath.Join(inboxDir, "failed")
	mustMkdir(t, failedDir)
	mustWriteFile(t, filepath.Join(failedDir, "article.md"), []byte("https://example.com/existing\n"))

	path := filepath.Join(inboxDir, "article.md")
	mustWriteFile(t, path, []byte("https://example.com/new\n"))

	newPath, err := MoveToFailed(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	wantPath := filepath.Join(failedDir, "article-2.md")
	if newPath != wantPath {
		t.Errorf("expected collision to resolve to %q, got %q", wantPath, newPath)
	}

	// The pre-existing file must be untouched.
	existing := string(mustReadFile(t, filepath.Join(failedDir, "article.md")))
	if !strings.Contains(existing, "https://example.com/existing") {
		t.Errorf("expected pre-existing failed file to be untouched, got %q", existing)
	}

	// A second collision (article.md AND article-2.md both already taken)
	// must resolve to article-3.md, chaining the suffix search rather than
	// stopping at -2.
	mustWriteFile(t, path, []byte("https://example.com/newer\n"))

	newPath2, err := MoveToFailed(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	wantPath2 := filepath.Join(failedDir, "article-3.md")
	if newPath2 != wantPath2 {
		t.Errorf("expected second collision to resolve to %q, got %q", wantPath2, newPath2)
	}

	newerContent := string(mustReadFile(t, wantPath2))
	if newerContent != "https://example.com/newer\n" {
		t.Errorf("expected article-3.md to hold the new file's content, got %q", newerContent)
	}

	// The two earlier files must remain untouched by the second move.
	stillExisting := string(mustReadFile(t, filepath.Join(failedDir, "article.md")))
	if !strings.Contains(stillExisting, "https://example.com/existing") {
		t.Errorf("expected article.md to remain untouched, got %q", stillExisting)
	}
	stillNew := string(mustReadFile(t, filepath.Join(failedDir, "article-2.md")))
	if !strings.Contains(stillNew, "https://example.com/new") {
		t.Errorf("expected article-2.md to remain untouched, got %q", stillNew)
	}
}

// TestRecordFailure_NoLeftoverTmpFileAndCorrectMode pins that RecordFailure's
// atomic write (writeFileAtomic) leaves no stray ".tmp" file behind in the
// inbox directory after a successful write, and that the rewritten file
// keeps the same 0o644 mode the original file was written with.
func TestRecordFailure_NoLeftoverTmpFileAndCorrectMode(t *testing.T) {
	dir := t.TempDir()
	inboxDir := filepath.Join(dir, "inbox")
	mustMkdir(t, inboxDir)
	path := filepath.Join(inboxDir, "article.md")
	mustWriteFile(t, path, []byte("https://example.com/article\n"))

	if _, err := RecordFailure(path, "boom"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	entries, err := os.ReadDir(inboxDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("expected no leftover .tmp file in inbox/, found %q", e.Name())
		}
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("expected file mode 0o644, got %o", info.Mode().Perm())
	}
}

// TestRecordFailure_NoSpaceAfterColonNoLeftoverDuplicate pins a round-2
// review fix: a hand-edited "attempts:3" (no space after the colon) must
// still be recognised as the attempts key, or the rewrite leaves both the
// old and new key behind (duplicate YAML keys).
func TestRecordFailure_NoSpaceAfterColonNoLeftoverDuplicate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "article.md")
	original := "---\n" +
		"attempts:3\n" +
		"last_error:\"old error\"\n" +
		"---\n" +
		"https://example.com/article\n"
	mustWriteFile(t, path, []byte(original))

	attempts, err := RecordFailure(path, "new error")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if attempts != 4 {
		t.Errorf("expected attempts 4 (parsed from the no-space \"attempts:3\"), got %d", attempts)
	}

	content := string(mustReadFile(t, path))
	if n := strings.Count(content, "attempts:"); n != 1 {
		t.Errorf("expected exactly one attempts: key, got %d in %q", n, content)
	}
	if n := strings.Count(content, "last_error:"); n != 1 {
		t.Errorf("expected exactly one last_error: key, got %d in %q", n, content)
	}
}

// TestRecordFailure_StripsControlCharacters pins a round-2 review fix:
// control characters other than \r and \n (e.g. from a raw HTTP response
// body embedded in an error message) must not reach the YAML frontmatter
// unescaped, since vault.QuoteYAMLValue only escapes backslash and quote.
func TestRecordFailure_StripsControlCharacters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "article.md")
	mustWriteFile(t, path, []byte("https://example.com/article\n"))

	reason := "bad response: \x00\x01\x1b[31merror\x1b[0m\x7f"
	if _, err := RecordFailure(path, reason); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	content := string(mustReadFile(t, path))
	for _, r := range content {
		if unicode.IsControl(r) && r != '\n' {
			t.Fatalf("expected no control characters (other than the line-ending \\n) in rewritten file, found %q in %q", r, content)
		}
	}

	// The frontmatter must still be valid enough for the existing parser
	// to read it back.
	if got := parseAttempts(content); got != 1 {
		t.Errorf("expected attempts to still parse as 1 after stripping control characters, got %d", got)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	return data
}
