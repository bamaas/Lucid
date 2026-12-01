package inbox

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"lucidvault/internal/notes"
	"lucidvault/internal/vault"
)

// MaxAttempts is the number of failed scrape attempts an inbox item
// tolerates before it is parked in inbox/failed/ (ADR-032).
const MaxAttempts = 5

// Item represents a parsed inbox file ready for processing.
type Item struct {
	Path     string   // absolute path to the inbox file
	URL      string   // extracted URL
	Title    string   // from frontmatter or filename
	Tags     []string // from frontmatter (optional)
	Attempts int      // failed scrape attempts so far, from frontmatter (ADR-032)
}

// Scan reads all .md files from vaultPath/inbox/ and parses them into Items.
// Files without a valid URL are skipped with a warning. inbox/failed/ is a
// subdirectory, never a top-level .md file, so os.ReadDir's non-recursive
// listing already excludes it.
func Scan(vaultPath string) ([]Item, error) {
	inboxDir := filepath.Join(vaultPath, "inbox")

	if _, err := os.Stat(inboxDir); os.IsNotExist(err) {
		return nil, nil
	}

	entries, err := os.ReadDir(inboxDir)
	if err != nil {
		return nil, fmt.Errorf("reading inbox directory: %w", err)
	}

	var items []Item
	for _, entry := range entries {
		item, ok := parseEntry(inboxDir, entry)
		if ok {
			items = append(items, item)
		}
	}

	return items, nil
}

// ScanNext reads the inbox directory and returns the first valid item,
// skipping any paths in the skip set. Returns nil if no items remain.
func ScanNext(vaultPath string, skip map[string]bool) (*Item, error) {
	inboxDir := filepath.Join(vaultPath, "inbox")

	if _, err := os.Stat(inboxDir); os.IsNotExist(err) {
		return nil, nil
	}

	entries, err := os.ReadDir(inboxDir)
	if err != nil {
		return nil, fmt.Errorf("reading inbox directory: %w", err)
	}

	for _, entry := range entries {
		item, ok := parseEntry(inboxDir, entry)
		if ok && !skip[item.Path] {
			return &item, nil
		}
	}

	return nil, nil
}

func parseEntry(inboxDir string, entry os.DirEntry) (Item, bool) {
	if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
		return Item{}, false
	}
	if entry.Type()&os.ModeSymlink != 0 {
		return Item{}, false
	}

	absPath := filepath.Join(inboxDir, entry.Name())
	data, err := os.ReadFile(absPath)
	if err != nil {
		slog.Warn("skipping unreadable inbox file", "file", entry.Name(), "error", err)
		return Item{}, false
	}

	content := string(data)
	if strings.TrimSpace(content) == "" {
		slog.Warn("skipping empty inbox file", "file", entry.Name())
		return Item{}, false
	}

	url := extractURL(content)
	if url == "" {
		slog.Warn("skipping inbox file without URL", "file", entry.Name())
		return Item{}, false
	}

	title := notes.ParseTitle(content)
	if title == "" {
		title = notes.TitleFromFilename(entry.Name())
	}

	tags := notes.ParseFrontmatter(content)

	return Item{
		Path:     absPath,
		URL:      url,
		Title:    title,
		Tags:     tags,
		Attempts: parseAttempts(content),
	}, true
}

// Delete removes a processed inbox file. Returns nil if the file doesn't exist.
func Delete(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("deleting inbox file %s: %w", path, err)
	}
	return nil
}

// RecordFailure increments an inbox item's attempt count and records reason
// as its last_error in frontmatter, writing the file back atomically
// (ADR-032). Returns the new attempt count. If path no longer exists (the
// user deleted it between Scan and this call), ReadFile fails and the
// caller logs and skips the item for this cycle rather than recreating it.
// The read-then-rename is still a check-then-act race against a concurrent
// writer to the same path — the in-process MCP add_bookmark tool (when
// MCP_HTTP_ADDR is set), a LiveSync-synced Obsidian client, or another
// manual edit. This mirrors the same race the existing Scan-then-Delete
// path already has; accepted here for the same reason: the window is a
// single read+write and a same-slug collision is already rare.
func RecordFailure(path, reason string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("reading inbox file %s: %w", path, err)
	}

	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	attempts := parseAttempts(content) + 1

	newContent := rewriteFrontmatter(content, attempts, quoteLastError(reason))

	if err := writeFileAtomic(path, newContent); err != nil {
		return 0, fmt.Errorf("writing inbox file %s: %w", path, err)
	}

	return attempts, nil
}

// maxLastErrorRunes caps last_error so a verbose scrape error can't balloon
// the inbox item's frontmatter; it is for a human skimming Obsidian
// Properties, not a full diagnostic log.
const maxLastErrorRunes = 300

// quoteLastError collapses reason to a single line, truncates it, and
// quotes it for safe YAML embedding. Every control character (not just \r
// and \n — an upstream error can embed a raw HTTP response body) is mapped
// to a space, since vault.QuoteYAMLValue only escapes '\' and '"'.
func quoteLastError(reason string) string {
	reason = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, reason)
	reason = strings.TrimSpace(reason)

	runes := []rune(reason)
	if len(runes) > maxLastErrorRunes {
		reason = string(runes[:maxLastErrorRunes]) + "…"
	}

	return vault.QuoteYAMLValue(reason)
}

// rewriteFrontmatter returns content with its top-level attempts: and
// last_error: lines replaced by the given values, appended as the last
// frontmatter lines; every other line, including indented/nested ones, is
// kept in order. Content without a valid frontmatter block gets a new one
// prepended, with the original content kept unchanged after it.
func rewriteFrontmatter(content string, attempts int, lastErrorQuoted string) string {
	attemptsLine := fmt.Sprintf("attempts: %d", attempts)
	lastErrorLine := fmt.Sprintf("last_error: %s", lastErrorQuoted)

	if !strings.HasPrefix(content, "---") {
		return "---\n" + attemptsLine + "\n" + lastErrorLine + "\n---\n\n" + content
	}

	body := content[3:]
	const fmEnd = "\n---"
	end := strings.Index(body, fmEnd)
	if end == -1 {
		// Malformed: opening fence with no closing fence. Treat as no
		// frontmatter rather than guess where one might have been intended.
		return "---\n" + attemptsLine + "\n" + lastErrorLine + "\n---\n\n" + content
	}

	frontmatter := body[:end]
	rest := body[end+len(fmEnd):] // everything after the closing ---, leading \n kept

	var kept []string
	for _, line := range strings.Split(frontmatter, "\n") {
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			kept = append(kept, line) // indented/nested line — never removed
			continue
		}
		trimmed := strings.TrimSpace(line)
		// The colon already ends the key name (e.g. "attempts:3" with no
		// space must still be recognised, or the rewrite would leave a
		// duplicate key behind).
		if strings.HasPrefix(trimmed, "attempts:") || strings.HasPrefix(trimmed, "last_error:") {
			continue
		}
		kept = append(kept, line)
	}
	kept = append(kept, attemptsLine, lastErrorLine)

	return "---" + strings.Join(kept, "\n") + "\n---" + rest
}

// parseAttempts extracts the top-level "attempts:" integer from frontmatter.
// Missing, non-integer, or negative returns 0. Mirrors the parsing style of
// notes.ParseTitle: top-level key only, no YAML library.
func parseAttempts(content string) int {
	content = strings.ReplaceAll(content, "\r\n", "\n")

	if !strings.HasPrefix(content, "---") {
		return 0
	}
	body := content[3:]
	end := strings.Index(body, "\n---")
	if end == -1 {
		return 0
	}
	frontmatter := body[:end]

	for _, line := range strings.Split(frontmatter, "\n") {
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			continue // indented/nested key, not top-level
		}
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "attempts:") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(trimmed, "attempts:"))
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return 0
		}
		return n
	}
	return 0
}

// writeFileAtomic writes content to path via a temp file in the same
// directory (name not ending in .md, so a concurrent Scan never sees it)
// followed by os.Rename, so a concurrent Scan never observes a
// half-written file.
func writeFileAtomic(path, content string) error {
	dir := filepath.Dir(path)
	tmpPath := filepath.Join(dir, "."+filepath.Base(path)+".tmp")

	if err := os.WriteFile(tmpPath, []byte(content), 0o644); err != nil {
		return fmt.Errorf("writing temp file %s: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("renaming %s to %s: %w", tmpPath, path, err)
	}
	return nil
}

// MoveToFailed moves an inbox item that has exceeded MaxAttempts into
// inbox/failed/ (ADR-032), creating that directory if needed. Never
// overwrites an existing file: a name collision gets a numeric suffix
// (<stem>-2<ext>, <stem>-3<ext>, ...).
func MoveToFailed(path string) (string, error) {
	dir := filepath.Dir(path)
	failedDir := filepath.Join(dir, "failed")
	if err := os.MkdirAll(failedDir, 0o755); err != nil {
		return "", fmt.Errorf("creating %s: %w", failedDir, err)
	}

	base := filepath.Base(path)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)

	// fileExists-then-Rename is a check-then-act race against another
	// writer landing a same-named file in inbox/failed/ first. Accepted:
	// nothing else in this codebase writes there today, and a collision
	// only costs an extra numeric suffix, never data loss.
	candidate := filepath.Join(failedDir, base)
	for n := 2; fileExists(candidate); n++ {
		candidate = filepath.Join(failedDir, fmt.Sprintf("%s-%d%s", stem, n, ext))
	}

	if err := os.Rename(path, candidate); err != nil {
		return "", fmt.Errorf("moving %s to %s: %w", path, candidate, err)
	}
	return candidate, nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// extractURL finds the first line starting with "http" after any frontmatter.
func extractURL(content string) string {
	content = strings.ReplaceAll(content, "\r\n", "\n")

	body := content
	if strings.HasPrefix(content, "---") {
		rest := content[3:]
		const fmEnd = "\n---"
		end := strings.Index(rest, fmEnd)
		if end != -1 {
			body = rest[end+len(fmEnd):]
		}
	}

	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
			u, err := url.Parse(line)
			if err != nil || u.Host == "" {
				continue
			}
			return line
		}
	}

	return ""
}
