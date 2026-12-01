package scraper

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/markusmobius/go-trafilatura"
)

// extractArticle pulls the main readable text out of an HTML page (shared by
// the direct-fetch and Wayback steps, docs/adr/033-scraper-fallback-chain.md
// section 4.3/5.4). It prepends "# <title>\n\n" when go-trafilatura found a
// page title, so the Raw Page names the article even when the body's own
// first heading differs.
func extractArticle(body []byte, pageURL *url.URL) (string, error) {
	result, err := trafilatura.Extract(bytes.NewReader(body), trafilatura.Options{
		EnableFallback:  true,
		ExcludeComments: true,
		OriginalURL:     pageURL,
	})
	if err != nil {
		return "", fmt.Errorf("no content extracted: %w", err)
	}

	text := strings.TrimSpace(result.ContentText)
	if text == "" {
		return "", errors.New("no content extracted")
	}

	if title := strings.TrimSpace(result.Metadata.Title); title != "" {
		text = fmt.Sprintf("# %s\n\n%s", title, text)
	}

	return text, nil
}
