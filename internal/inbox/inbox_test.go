package inbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
	path := filepath.Join(dir, "article.md")
	mustWriteFile(t, path, []byte("https://example.com/article\n"))

	attempts, err := RecordFailure(path, "jina returned 500 for https://example.com/article")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if attempts != 1 {
		t.Errorf("expected attempts 1, got %d", attempts)
	}

	content := string(mustReadFile(t, path))
	if !strings.HasPrefix(content, "---\n") {
		t.Fatalf("expected frontmatter to be added, got %q", content)
	}
	if !strings.Contains(content, "attempts: 1") {
		t.Errorf("expected attempts: 1 in content, got %q", content)
	}
	if !strings.Contains(content, "last_error:") {
		t.Errorf("expected last_error in content, got %q", content)
	}
	if !strings.Contains(content, "https://example.com/article") {
		t.Errorf("expected original URL body to survive, got %q", content)
	}
}

func TestRecordFailure_PreservesTitleTagsAndURL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "article.md")
	original := "---\n" +
		"title: \"My Article\"\n" +
		"tags:\n" +
		"  - golang\n" +
		"  - testing\n" +
		"---\n" +
		"https://example.com/article\n"
	mustWriteFile(t, path, []byte(original))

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
	if !strings.Contains(content, "https://example.com/article") {
		t.Errorf("expected URL body to survive, got %q", content)
	}
	if !strings.Contains(content, "attempts: 1") {
		t.Errorf("expected attempts: 1, got %q", content)
	}
}

func TestRecordFailure_IncrementsAndReplaces(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "article.md")
	original := "---\n" +
		"attempts: 3\n" +
		"last_error: \"old error\"\n" +
		"---\n" +
		"https://example.com/article\n"
	mustWriteFile(t, path, []byte(original))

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
}

func TestRecordFailure_SingleLineTruncatedQuoted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "article.md")
	mustWriteFile(t, path, []byte("https://example.com/article\n"))

	longReason := "line one\nline two: with a colon\r\nline three \"quoted\" " + strings.Repeat("x", 400)

	if _, err := RecordFailure(path, longReason); err != nil {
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
	if !strings.Contains(value, "…") {
		t.Errorf("expected truncation marker for a long reason, got %q", value)
	}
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
}

func TestRecordFailure_CRLF(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "article.md")
	original := "---\r\ntitle: \"CRLF Article\"\r\n---\r\nhttps://example.com/article\r\n"
	mustWriteFile(t, path, []byte(original))

	if _, err := RecordFailure(path, "boom"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	content := string(mustReadFile(t, path))
	if strings.Contains(content, "\r") {
		t.Errorf("expected CRLF to be normalised to LF, got %q", content)
	}
	if !strings.Contains(content, "https://example.com/article") {
		t.Errorf("expected URL to survive, got %q", content)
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
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	return data
}
