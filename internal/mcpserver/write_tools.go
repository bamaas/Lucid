package mcpserver

import (
	"fmt"
	"strings"
	"time"

	"lucidvault/internal/store"
	"lucidvault/internal/vault"
)

// DeleteResult holds the outcome of a page deletion.
type DeleteResult struct {
	Slug         string   `json:"slug"`
	DanglingRefs []string `json:"dangling_refs"`
}

// HandleUpdateWiki replaces the content of a ## section in a wiki page.
// It preserves frontmatter, other sections, and handles code blocks containing ##.
// If the section is "Related", it syncs edges via UpsertEdgesFrom.
// File mutations are wrapped in WithFileLock (D4).
func HandleUpdateWiki(v *vault.Vault, db *store.Store, slug, section, content string) error {
	if err := validateWikiSlug(slug); err != nil {
		return err
	}
	// Read, parse, and write inside the file lock.
	err := db.WithFileLock(func() error {
		relPath := "wiki/" + slug + ".md"
		existing, err := v.ReadFile(relPath)
		if err != nil {
			return fmt.Errorf("reading wiki page %q: %w", slug, err)
		}

		// Split into frontmatter and body.
		frontmatter, body := splitFrontmatter(existing)

		// Update last_updated in frontmatter.
		frontmatter = upsertFrontmatterField(frontmatter, "last_updated", time.Now().Format("2006-01-02"))

		// Parse sections from body, respecting code blocks.
		sections := parseSections(body)

		// Find and replace the target section.
		found := false
		for i, s := range sections {
			if s.heading == section {
				sections[i].content = content + "\n"
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("section %q not found in wiki page %q", section, slug)
		}

		// Rebuild the page.
		var b strings.Builder
		b.WriteString(frontmatter)
		for _, s := range sections {
			b.WriteString(s.raw())
		}

		newContent := b.String()
		if _, err := v.WriteWiki(slug+".md", newContent); err != nil {
			return fmt.Errorf("writing wiki page %q: %w", slug, err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	// Sync edges outside the file lock (DB operations use their own connection).
	if section == "Related" {
		links := ParseWikiLinks("## Related\n" + content)
		var edges []store.Edge
		for _, link := range links {
			edges = append(edges, store.Edge{
				FromSlug: slug,
				ToSlug:   link,
				Type:     "wikilink",
			})
		}
		if err := db.UpsertEdgesFrom(slug, "wikilink", edges); err != nil {
			return fmt.Errorf("syncing edges for %q: %w", slug, err)
		}
	}

	return nil
}

// resolveDeleteTarget resolves a delete_page argument (a bare wiki slug, or a
// notes/<path> form) to the wiki slug to operate on and the note source
// paths (if any) that own that wiki page. A notes/-prefixed argument is
// looked up directly as a note record, which carries its own wiki_path
// (issue #93 — a note's wiki copy is flat at wiki/<slug>.md, never guessed
// from the note's own filename). Any other argument is treated as the wiki
// slug itself, and its owning notes (if it is a note's page rather than a
// bookmark's) are found via NotesByWikiPath (issue #94). The resolved
// wikiSlug is always run through validateWikiSlug before use — on the bare
// slug branch directly, and on the notes/ branch's rec.WikiPath-derived slug
// as defence in depth — to reject a traversal before it is joined into a
// file path (issue #124).
func resolveDeleteTarget(db *store.Store, arg string) (wikiSlug string, notePaths []string, err error) {
	if strings.HasPrefix(arg, "notes/") {
		notePath := arg
		if !strings.HasSuffix(notePath, ".md") {
			notePath += ".md"
		}
		rec, found, err := db.GetNote(notePath)
		if err != nil {
			return "", nil, fmt.Errorf("looking up note %q: %w", notePath, err)
		}
		if !found {
			return "", nil, fmt.Errorf("note %q not found", notePath)
		}
		if rec.WikiPath == "" {
			return "", nil, fmt.Errorf("note %q has no wiki page", notePath)
		}
		wikiSlug = strings.TrimSuffix(strings.TrimPrefix(rec.WikiPath, "wiki/"), ".md")
		if err := validateWikiSlug(wikiSlug); err != nil {
			return "", nil, fmt.Errorf("note %q has invalid wiki path: %w", notePath, err)
		}
	} else {
		if err := validateWikiSlug(arg); err != nil {
			return "", nil, err
		}
		wikiSlug = arg
	}

	notePaths, err = db.NotesByWikiPath("wiki/" + wikiSlug + ".md")
	if err != nil {
		return "", nil, fmt.Errorf("looking up notes owning wiki/%s.md: %w", wikiSlug, err)
	}
	return wikiSlug, notePaths, nil
}

// HandleDeletePage deletes a vault page and all its artifacts.
// It collects inbound edges before deletion (D12), then removes:
// wiki file, source file (raw/ for a bookmark, notes/ for a note),
// index entry, all edges, and DB record.
// Returns a DeleteResult with dangling references.
// File mutations are wrapped in WithFileLock (D4).
func HandleDeletePage(v *vault.Vault, db *store.Store, slug string) (*DeleteResult, error) {
	var danglingRefs []string
	var wikiSlug string
	var notePaths []string

	// All checks and mutations inside the lock to avoid TOCTOU races.
	err := db.WithFileLock(func() error {
		var err error
		wikiSlug, notePaths, err = resolveDeleteTarget(db, slug)
		if err != nil {
			return err
		}

		// D12: Collect inbound edges BEFORE any deletion.
		if !v.FileHasContent("wiki/" + wikiSlug + ".md") {
			return fmt.Errorf("wiki page %q not found", wikiSlug)
		}

		inbound, err := db.GetInboundEdges(wikiSlug)
		if err != nil {
			return fmt.Errorf("collecting inbound edges for %q: %w", wikiSlug, err)
		}

		danglingRefs = make([]string, 0, len(inbound))
		for _, e := range inbound {
			danglingRefs = append(danglingRefs, e.FromSlug)
		}

		// Delete the note's source file(s), if this page belongs to a note.
		// If multiple notes own the same wiki page (duplicate wiki_path rows,
		// issue #95), an earlier iteration's source file may already be
		// deleted by the time a later one fails. Either way, the wiki file,
		// index, and DB records below are left untouched, and the call is
		// safe to retry since DeleteFile tolerates an already-missing file.
		for _, p := range notePaths {
			if err := v.DeleteFile(p); err != nil {
				return fmt.Errorf("deleting note source %q: %w", p, err)
			}
		}

		// Delete wiki file.
		if err := v.DeleteFile("wiki/" + wikiSlug + ".md"); err != nil {
			return fmt.Errorf("deleting wiki file %q: %w", wikiSlug, err)
		}

		// Delete raw file (if exists, no error if missing).
		_ = v.DeleteFile("raw/" + wikiSlug + ".md")

		// Remove from index.
		if err := v.RemoveFromIndex(wikiSlug); err != nil {
			return fmt.Errorf("removing %q from index: %w", wikiSlug, err)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	// DB operations outside the lock.
	if err := db.DeleteEdgesInvolving(wikiSlug); err != nil {
		return nil, fmt.Errorf("deleting edges for %q: %w", wikiSlug, err)
	}

	// Clean up DB record (D7).
	if len(notePaths) > 0 {
		for _, p := range notePaths {
			if err := db.DeleteNote(p); err != nil {
				return nil, fmt.Errorf("deleting note record %q: %w", p, err)
			}
		}
	} else {
		wikiPath := "wiki/" + wikiSlug + ".md"
		if err := db.DeleteBookmarkByWikiPath(wikiPath); err != nil {
			return nil, fmt.Errorf("deleting bookmark record for %q: %w", wikiPath, err)
		}
	}

	return &DeleteResult{
		Slug:         wikiSlug,
		DanglingRefs: danglingRefs,
	}, nil
}

// HandleEditPage replaces the entire body of an existing wiki page, preserving
// frontmatter verbatim except for a bumped last_updated field. Unlike
// HandleUpdateWiki (section-scoped), this is a whole-body replace: no section
// parsing, and all [[wikilinks]] anywhere in the new body are re-derived as
// edges (superset of HandleUpdateWiki's Related-only edge sync).
// File mutations are wrapped in WithFileLock (D4).
func HandleEditPage(v *vault.Vault, db *store.Store, slug, body string) error {
	if err := validateWikiSlug(slug); err != nil {
		return err
	}
	if strings.TrimSpace(body) == "" {
		return fmt.Errorf("content is required")
	}

	err := db.WithFileLock(func() error {
		relPath := "wiki/" + slug + ".md"
		existing, err := v.ReadFile(relPath)
		if err != nil {
			return fmt.Errorf("reading wiki page %q: %w", slug, err)
		}

		// Split off the existing (system-owned) frontmatter; discard the old body.
		frontmatter, _ := splitFrontmatter(existing)
		frontmatter = upsertFrontmatterField(frontmatter, "last_updated", time.Now().Format("2006-01-02"))

		// Normalize the caller's body to exactly one trailing newline.
		newBody := strings.Trim(body, "\n") + "\n"

		var newContent string
		if frontmatter == "" {
			// No frontmatter to preserve — match HandleUpdateWiki's behavior of
			// not fabricating one.
			newContent = newBody
		} else {
			// Single separating blank line between frontmatter and body.
			newContent = frontmatter + "\n" + newBody
		}

		if _, err := v.WriteWiki(slug+".md", newContent); err != nil {
			return fmt.Errorf("writing wiki page %q: %w", slug, err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	// Re-derive edges from the whole new body (outside the lock; DB uses its
	// own connection). This replaces the slug's full outbound edge set.
	links := ParseWikiLinks(body)
	var edges []store.Edge
	for _, link := range links {
		edges = append(edges, store.Edge{
			FromSlug: slug,
			ToSlug:   link,
			Type:     "wikilink",
		})
	}
	if err := db.UpsertEdgesFrom(slug, "wikilink", edges); err != nil {
		return fmt.Errorf("syncing edges for %q: %w", slug, err)
	}

	return nil
}

// sectionBlock represents a parsed section of a markdown document.
type sectionBlock struct {
	heading string // heading text (without "## "), empty for preamble
	prefix  string // the "## Heading\n" line, empty for preamble
	content string // content after the heading line
}

func (s sectionBlock) raw() string {
	return s.prefix + s.content
}

// parseSections splits a markdown body (no frontmatter) into sections by ## headings.
// It respects fenced code blocks (``` or ~~~) — headings inside code blocks are ignored.
func parseSections(body string) []sectionBlock {
	lines := strings.Split(body, "\n")
	var sections []sectionBlock
	var current sectionBlock
	var contentLines []string
	inFence := false
	var fenceMarker string

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// Track fenced code blocks.
		if !inFence {
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				inFence = true
				fenceMarker = trimmed[:3]
				contentLines = append(contentLines, line)
				continue
			}
		} else {
			if strings.HasPrefix(trimmed, fenceMarker) && strings.TrimSpace(strings.TrimLeft(trimmed, fenceMarker[:1])) == "" {
				inFence = false
			}
			contentLines = append(contentLines, line)
			continue
		}

		// Check for ## heading (not inside code block).
		if strings.HasPrefix(line, "## ") {
			// Save current section. Add trailing "\n" because Split consumed
			// the line separator between the last content line and this heading.
			current.content = strings.Join(contentLines, "\n") + "\n"
			sections = append(sections, current)

			// Start new section.
			heading := strings.TrimPrefix(line, "## ")
			heading = strings.TrimSpace(heading)
			current = sectionBlock{
				heading: heading,
				prefix:  line + "\n",
			}
			contentLines = nil
			continue
		}

		contentLines = append(contentLines, line)
	}

	// Save final section.
	current.content = strings.Join(contentLines, "\n")
	sections = append(sections, current)

	return sections
}

// splitFrontmatter separates YAML frontmatter from the body.
// Returns the frontmatter (including --- delimiters and trailing newline) and the body.
func splitFrontmatter(content string) (string, string) {
	if !strings.HasPrefix(content, "---\n") && content != "---" {
		return "", content
	}

	rest := content[3:]
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return "", content
	}

	// Include closing --- and newline.
	end := 3 + idx + 4 // "---" + rest[:idx] + "\n---"
	frontmatter := content[:end]
	body := content[end:]
	if strings.HasPrefix(body, "\n") {
		frontmatter += "\n"
		body = body[1:]
	}

	return frontmatter, body
}

// upsertFrontmatterField adds or updates a field in YAML frontmatter.
func upsertFrontmatterField(frontmatter, key, value string) string {
	entry := key + ": " + value
	lines := strings.Split(frontmatter, "\n")

	// Find existing field.
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), key+":") {
			lines[i] = entry
			return strings.Join(lines, "\n")
		}
	}

	// Insert before closing ---.
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == "---" {
			lines = append(lines[:i+1], lines[i:]...)
			lines[i] = entry
			return strings.Join(lines, "\n")
		}
	}

	return frontmatter
}
