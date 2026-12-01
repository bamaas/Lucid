package scraper

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// minContentChars is the minimum length (in runes, whitespace collapsed) a
// real scraped page must have. Jina's own header (Title/URL Source/Markdown
// Content:) alone is about 100 chars, so a stub-like body falls under this.
const minContentChars = 200

// blockPageMaxChars caps how short a body must be before a block-marker
// match disqualifies it. Known block pages are short (Reddit's is 357 chars
// of text through Jina; Cloudflare/Vercel interstitials are under 1,000). A
// real article that happens to mention one of these words is almost always
// longer than this cap.
const blockPageMaxChars = 2000

// blockMarkers are lowercase substrings seen on known block/bot-check pages.
// Each is the interstitial's own wording, not a bare keyword: a bare
// "captcha" or "just a moment" also matches a reCAPTCHA footer badge
// ("protected by reCAPTCHA...") or ordinary prose ("takes just a moment"),
// which real short pages legitimately contain.
var blockMarkers = []string{
	"blocked by network security",            // Reddit
	"just a moment...",                       // Cloudflare interstitial title (with ellipsis)
	"checking your browser before accessing", // Cloudflare legacy interstitial body
	"verify you are human",                   // Cloudflare / generic challenge body
	"vercel security checkpoint",             // Vercel
	"complete the captcha",                   // challenge-page phrasing, not the reCAPTCHA badge alone
	"target url returned error",              // Jina's own 403 warning header
}

// minScriptLines is the minimum number of non-empty, non-fenced lines
// required before the script-code rule can decide; a short snippet isn't
// enough evidence either way.
const minScriptLines = 20

// checkContent rejects a Jina 200 body that is not real page content: too
// short, a block/bot-check page, or script code instead of text.
func checkContent(content string) error {
	text := strings.Join(strings.Fields(content), " ")
	n := utf8.RuneCountInString(text)

	if n < minContentChars {
		return fmt.Errorf("content too short (%d chars)", n)
	}

	if n < blockPageMaxChars {
		lower := strings.ToLower(text)
		for _, marker := range blockMarkers {
			if strings.Contains(lower, marker) {
				return fmt.Errorf("block page detected (%q)", marker)
			}
		}
	}

	if looksLikeScriptCode(content) {
		return fmt.Errorf("content looks like script code, not text")
	}

	return nil
}

// fenceMarkers are the Markdown code-fence delimiters that toggle
// in/out-of-fence state: triple backtick and triple tilde.
var fenceMarkers = []string{"```", "~~~"}

// isFenceLine reports whether line is a fence delimiter on its own line
// (optionally followed by a language tag, e.g. "```go"), as opposed to an
// inline code span that opens and closes the same fence on one line (e.g.
// "“ `x` “"), which must not toggle fence state.
func isFenceLine(line string) bool {
	for _, marker := range fenceMarkers {
		if rest, ok := strings.CutPrefix(line, marker); ok && !strings.Contains(rest, marker) {
			return true
		}
	}
	return false
}

// looksLikeScriptCode reports whether content is mostly script code rather
// than prose: among non-empty lines outside fenced (``` or ~~~) code
// blocks, there are at least minScriptLines, and more than half end (after
// trimming trailing whitespace) in ';', '{' or '}'.
func looksLikeScriptCode(content string) bool {
	inFence := false
	var total, codeLike int

	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimRight(line, " \t\r")
		trimmedLeft := strings.TrimSpace(trimmed)
		if isFenceLine(trimmedLeft) {
			inFence = !inFence
			continue
		}
		if inFence || trimmedLeft == "" {
			continue
		}
		total++
		last := trimmed[len(trimmed)-1]
		if last == ';' || last == '{' || last == '}' {
			codeLike++
		}
	}

	if total < minScriptLines {
		return false
	}
	return codeLike*2 > total
}
