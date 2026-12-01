package scraper

import "errors"

// ErrScrapeFailed marks a scrape that produced no usable content: an error,
// a non-success status, or a 200 whose body is not the page itself (a block
// or bot-check page, near-empty text, or script code). The caller
// (cmd/main.go) owns retry/backoff via the inbox item's attempt count
// (docs/adr/032-scrape-failure-keeps-inbox-item.md); Scrape itself never
// retries.
var ErrScrapeFailed = errors.New("scrape failed")

// errSkip marks a chain step (docs/adr/033-scraper-fallback-chain.md) that
// does not apply to the target URL at all — currently only the GitHub README
// step, for any URL that is not a GitHub repo root. A skipped step is not
// listed among the failure reasons in the final ErrScrapeFailed message.
var errSkip = errors.New("step does not apply to this URL")
