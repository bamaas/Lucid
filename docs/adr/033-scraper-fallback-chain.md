# 033 — Scraper Fallback Chain (amends ADR-005, confirms ADR-002)

## Status

Accepted (amends ADR-005 "Jina Reader over Custom Scraping"; builds on ADR-032; amended by ADR-034: optional Tavily last step)

## Context

ADR-005 made Jina Reader the only scraper for web pages and rejected custom scraping. In issue #115, Jina alone failed on Reddit (block page), devpod.sh (a JavaScript polyfill instead of the page) and, intermittently, on GitHub (anonymous access blocked) and Medium. A one-off test of 11 failed URLs showed that a free chain — GitHub's README API, Jina, a direct fetch with go-trafilatura extraction, and the Wayback Machine's latest snapshot with go-trafilatura — covered 11 of 11. go-trafilatura is pure Go (Apache-2.0) and scores F1 ≈ 0.91 on its benchmark.

## Decision

For non-YouTube URLs, `scraper.Scrape` tries an ordered chain — GitHub README API (repo root URLs only), Jina Reader, direct GET + go-trafilatura, Wayback snapshot + go-trafilatura — and returns the first result that passes ADR-032's content check, or an error wrapping `ErrScrapeFailed` listing every step's reason.

## Rejected

- **Jina only (ADR-005 as is).** Leaves Reddit, devpod.sh and every Jina outage or rate limit to ADR-032's retry cap, which then parks valid URLs.
- **Direct fetch before Jina.** Jina handles JavaScript-rendered pages and PDFs, and its markdown keeps links and headings; direct fetch is the better fallback, not the better default.
- **Headless browser (chromedp, Rod) or self-hosted Firecrawl / Crawl4AI.** Needs Chromium in a `FROM scratch` image or another container, has no anti-bot layer, and scored lower on precision than Trafilatura.
- **go-readability or go-domdistiller instead of go-trafilatura.** Lower F1 on the same benchmark (0.875 / 0.867); go-trafilatura already uses them as its own fallback.
- **Wayback Availability API.** Unreliable; the CDX API is what the Internet Archive recommends.
- **Reddit `.json` API.** Returned 403 in the test; Wayback covers Reddit.
- **`GITHUB_TOKEN` for the README API.** Unauthenticated access allows 60 requests/hour, one per GitHub repo item per cycle, and a failure falls through to Jina. Add a token when someone hits the limit.
- **Converting go-trafilatura's HTML to markdown with another library.** The Raw Page only feeds Enrichment, which works on plain text; go-trafilatura's text output avoids a second dependency.

## Consequences

- New dependency `github.com/markusmobius/go-trafilatura` (pure Go). ADR-002 holds: `CGO_ENABLED=0` builds and the `FROM scratch` image are unchanged.
- `go.mod`'s `go` directive rises from 1.25.13 to 1.26.0: go-trafilatura itself only needs `go 1.22`, but clearing govulncheck's `x/net/html` findings means `golang.org/x/net`/`x/text`/`x/sys` go to their latest versions, which declare `go 1.26.0`. `.mise/config.toml` already pins `go = "1.26.11"`, so `mise run build:binary`/`build:image` are unaffected.
- New outbound hosts: `api.github.com`, the bookmarked site itself (direct fetch), and `web.archive.org`. The direct fetch refuses loopback, private, link-local and unspecified addresses (checked on the resolved IP, including after redirects), so an inbox URL cannot make LucidVault read its own network.
- Worst case per URL rises from one 30 s Jina call to four steps (up to ~2 minutes, ~2.5 minutes for a GitHub repo-root URL, since Wayback makes two sequential 30 s calls) before an item counts a failed attempt. The poll loop is sequential, so a bad cycle is slower, not heavier.
- A Wayback result can be an old snapshot of the page. Accepted: an older full page is better than a retry-then-park; the log names the source.
- `scraper.Result` gains `Source` (`github`, `jina`, `direct`, `wayback`, `supadata`) so tests and the log line can tell which step produced the content.
- The content check from ADR-032 now also decides when to move on to the next step, so a Jina block page or polyfill falls through to direct fetch or Wayback instead of failing the item.
- ADR-005's "single HTTP call" and "no control over parsing quality" consequences no longer hold for fallback steps; Jina stays the main scraper for everything but GitHub repo roots.
- Verify with: `grep -n trafilatura go.mod` shows the dependency; `CGO_ENABLED=0 go build ./...` succeeds; `go test ./internal/scraper/ -run Chain` passes; `grep -nE 'chromedp|go-rod' go.mod` returns nothing.
