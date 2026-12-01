package scraper

import "errors"

// ErrScrapeFailed marks a scrape that produced no usable content: an error,
// a non-success status, or a 200 whose body is not the page itself (a block
// or bot-check page, near-empty text, or script code). The caller
// (cmd/main.go) owns retry/backoff via the inbox item's attempt count
// (docs/adr/032-scrape-failure-keeps-inbox-item.md); Scrape itself never
// retries.
var ErrScrapeFailed = errors.New("scrape failed")
