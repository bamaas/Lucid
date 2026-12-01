# 032 — A Failed Scrape Keeps the Inbox Item (supersedes ADR-005's fallback clause)

## Status

Accepted (supersedes the "fallback to minimal page" consequence of ADR-005; amends ADR-014)

## Context

When a scrape failed (an error, a non-200, or a 200 whose body was a block page), `processInboxItem` replaced the content with a title-plus-URL stub, enriched it, wrote raw and wiki pages, marked the URL processed and deleted the inbox item (issue #115). One vault collected 11 permanent `scrape-error` pages this way; 9 of the 11 URLs scraped fine a few days later, so most failures were transient. ADR-031 already rejected the same stub-on-failure pattern for enrichment.

## Decision

A failed or junk scrape is an error wrapping `scraper.ErrScrapeFailed`: nothing is written, the URL is not marked processed, and the inbox item stays with `attempts:` and `last_error:` in its frontmatter until the 5th failure moves it to `inbox/failed/`.

## Rejected

- **Keep writing a stub page.** Turns a transient failure into a permanent near-empty page that is never retried; same reason ADR-031 rejected it for enrichment.
- **Retry count in a SQLite table (`scrape_attempts`).** Needs a schema change and the user cannot see why an item is stuck; frontmatter is visible in Obsidian and needs no migration.
- **Write today's `scrape-error` stub once the cap is reached.** Brings the junk page back, just later; a file in `inbox/failed/` keeps the URL actionable.
- **Retry forever without a cap.** A permanently blocked URL would be fetched every poll cycle forever.
- **Accept any HTTP 200 as content.** Reddit returns 200 with "You've been blocked by network security"; devpod.sh returns a JavaScript polyfill through Jina.
- **Make the cap configurable (`SCRAPE_MAX_ATTEMPTS`).** No user has asked; a constant is enough until one does.

## Consequences

- `scraper.Scrape` validates content before returning `OK=true`. Junk is: under 200 characters of text after collapsing whitespace; a block-page marker in a body under 2,000 characters; or a body that looks like script code instead of text. The values and marker list live in one place in `internal/scraper` and are documented in `docs/plans/plan-scrape-failure-keeps-inbox-item.md`.
- YouTube transcripts (Supadata) use the same error path (`ErrScrapeFailed`) but only reject an empty transcript; a short video legitimately has a short transcript.
- Only scrape failures count attempts. An unavailable Enrichment Backend keeps ADR-031's behaviour: the cycle stops and `attempts` is not touched.
- `buildFallbackContent` is deleted. No new `scrape-error` pages are written; the existing ones are re-queued by hand (drop the URLs into `inbox/`).
- A user re-queues a parked item by moving it from `inbox/failed/` back to `inbox/`. With `attempts:` left at 5 it gets one more try; setting `attempts: 0` (or deleting the line) gives it 5 again.
- A Jina outage or rate limit that lasts 5 poll cycles (25 minutes at the default `POLL_INTERVAL`) parks every inbox item it touches. Accepted: the items are visible and one `mv` away from a retry; ADR-033's fallback chain and `JINA_API_KEY` reduce how often this happens.
- Raindrop items are recorded in the DB when the inbox file is created (`SyncToInbox`), so a parked Raindrop URL is not re-fed. A manual inbox item's URL stays unprocessed in the DB.
- ADR-005's "fallback to minimal page" consequence no longer holds; its Status line points here.
- Verify with: `grep -rn buildFallbackContent cmd/` returns nothing; `grep -rn ErrScrapeFailed internal/scraper cmd/main.go` shows the sentinel defined and checked; `go test ./cmd/ -run TestIssue115` passes.
