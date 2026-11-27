# Plan: A Failed Scrape Keeps the Inbox Item

See `docs/adr/032-scrape-failure-keeps-inbox-item.md` (supersedes ADR-005's fallback clause, amends ADR-014). Glossary: **Inbox Item** and **Failed Scrape** in `CONTEXT.md`. Issue: #115 (option A).

## Goal

A scrape that fails, or that returns a block page, near-empty text or script code, no longer becomes a permanent title-plus-URL page. The inbox item stays, is retried on later cycles, and is parked in `inbox/failed/` after 5 failed attempts.

## Scope

In:

- Content validation (junk detection) in `internal/scraper`.
- New sentinel `scraper.ErrScrapeFailed`; every failing `Scrape` path wraps it.
- `processInboxItem` returns the scrape error; `buildFallbackContent` is deleted.
- Attempt counting in inbox frontmatter (`attempts:`, `last_error:`) and parking in `inbox/failed/`.
- Docs: `CONTEXT.md`, ADR-005 Status line, `README.md`, `CLAUDE.md`.

Out:

- Fallback scrapers (GitHub API, direct + go-trafilatura, Wayback): PR B, ADR-033.
- `JINA_API_KEY`: PR C.
- Re-queuing the existing `scrape-error` pages (manual, release note only).
- A configurable cap, or a command to re-queue `inbox/failed/`.
- Changing the Jina client timeout.

## Requirements

### 1. Sentinel and error contract (`internal/scraper`)

1. Export `var ErrScrapeFailed = errors.New("scrape failed")` in `internal/scraper` (a new file `errors.go` or the top of `jina.go`).
2. Every path where `Scrape` cannot return usable content returns `(&Result{OK: false}, err)` with `errors.Is(err, ErrScrapeFailed) == true`. This covers:
   - invalid URL or scheme (today it returns a `nil` result; change it to `&Result{OK: false}`),
   - request build error, transport error (timeout, refused, DNS, TLS), body read error,
   - non-200 status from Jina,
   - a 200 whose body fails the content check (section 2),
   - every `YouTubeClient.FetchTranscript` failure (all existing error returns), plus an empty or whitespace-only transcript on 200 or on a `completed` job.
3. The error message names the URL and the reason, e.g. `scrape failed: jina returned 500 for https://example.com/a` or `scrape failed: content too short (57 chars) for https://example.com/a`. Use `fmt.Errorf("%w: ...", ErrScrapeFailed, ...)` or wrap the underlying error with both (`fmt.Errorf("%w: jina scrape of %s: %w", ErrScrapeFailed, url, err)`, Go ≥ 1.20 multi-`%w`) so `errors.Is` also still matches the transport error.
4. Context cancellation: when `ctx` is done, the returned error must satisfy `errors.Is(err, context.Canceled)` (or `DeadlineExceeded`). It may also wrap `ErrScrapeFailed`; `processInbox` checks `ctx.Err()` before counting an attempt (section 4), so shutdown never counts as a failed attempt.
5. On success: `&Result{Content: body, OK: true}, nil` — unchanged.

### 2. Content check (junk detection)

One unexported function in `internal/scraper`, e.g. `checkContent(content string) error`, applied to every Jina 200 body before `OK=true`. It is **not** applied to YouTube transcripts (only the empty check from 1.2).

Let `text` = `strings.Join(strings.Fields(content), " ")` (all whitespace runs collapsed, trimmed) and `n` = its length in runes. The checks, in order:

| # | Rule | Reason string |
|---|---|---|
| 1 | `n < 200` | `content too short (<n> chars)` |
| 2 | `n < 2000` and `strings.ToLower(text)` contains any block marker | `block page detected ("<marker>")` |
| 3 | Body looks like script code: among non-empty lines **outside** ```` ``` ```` fenced blocks, at least 20 lines, and more than 50% of them end (after trimming trailing whitespace) in `;`, `{` or `}` | `content looks like script code, not text` |

Block markers (lowercase, exact substrings), defined as one package-level slice:

- `blocked by network security` (Reddit)
- `just a moment` (Cloudflare interstitial)
- `vercel security checkpoint` (Vercel)
- `captcha` (generic; also matches `recaptcha`, `hcaptcha`)
- `target url returned error` (Jina's own `Warning: Target URL returned error 403: Forbidden` header line, seen on the Reddit block page)

Why these values (record them as a short comment next to the constants):

- **200 chars**: a real page is longer than its title plus a sentence; Jina's own header (`Title:`, `URL Source:`, `Markdown Content:`) alone is ~100 chars, so the old stub-like bodies fall under it.
- **2,000-char marker cap**: block pages are short (the Reddit one is 357 chars of text through Jina; Cloudflare and Vercel interstitials are well under 1,000). A real article that mentions "captcha" is almost always longer than 2,000 chars, so markers never reject it. The rare short real page that trips a marker ends in `inbox/failed/` with a readable `last_error`, which is a visible, recoverable outcome.
- **Script rule**: devpod.sh through Jina returns a 7.4 KB client-hints polyfill; 75% of its lines end in `;`, `{` or `}`. A normal page (mcpmarket.com, 16 KB) has 0%. Real code in an article is inside fences, which are excluded, so a code-heavy tutorial is not rejected. The 20-line minimum keeps a short snippet from deciding.

### 3. Pipeline (`cmd/main.go`)

1. `processInboxItem`: when `Scrape` returns an error, or a nil result, or `OK == false`, return `fmt.Errorf("scraping %s: %w", item.URL, err)` **before** writing anything (`WriteRaw` must not run). For a nil error with `!OK` (should not happen after section 1, but stay defensive) wrap `scraper.ErrScrapeFailed`.
2. Delete `buildFallbackContent` and its call. Fix the stale comments `// Scrape via Jina` / `// Enrich via Ollama` only if you touch those lines.
3. `processInbox`, in the error branch after the existing `enrich.ErrBackendUnavailable` check:
   - If `ctx.Err() != nil`: stop the loop as for a shutdown, do **not** record an attempt.
   - If `errors.Is(err, scraper.ErrScrapeFailed)`: call `inbox.RecordFailure(item.Path, err.Error())` (section 4).
     - Record error → `slog.Error("failed to record scrape failure", "path", ..., "error", ...)`; the item stays in the inbox and is skipped for the rest of this cycle (existing `failedPaths`).
     - `attempts >= inbox.MaxAttempts` → `inbox.MoveToFailed(item.Path)`; on success `slog.Warn("scrape failed too often, moved to inbox/failed", "url", item.URL, "attempts", attempts, "path", newPath, "error", err)`; on move error `slog.Error(...)` and the item stays.
     - Otherwise `slog.Warn("scrape failed, will retry next cycle", "url", item.URL, "attempts", attempts, "max", inbox.MaxAttempts, "error", err)`.
   - In every case add `item.Path` to `failedPaths`, increment `failed`, and **continue** with the next item (a scrape failure is per URL; it does not stop the cycle).
   - Any other error keeps today's behaviour (log, `failedPaths`, `failed++`, continue, no attempt counted).
4. An `enrich.ErrBackendUnavailable` error keeps ADR-031 behaviour exactly: stop the cycle, no attempt counted, file untouched.

### 4. Inbox file management (`internal/inbox`)

1. `const MaxAttempts = 5`.
2. `Item` gets `Attempts int`, parsed by `parseEntry` from a top-level `attempts:` key in the frontmatter. Missing, non-integer or negative → `0`. Use a small parser in `inbox` (same style as `notes.ParseTitle`: top-level key, no indentation); don't add a YAML library.
3. `RecordFailure(path, reason string) (attempts int, err error)`:
   - Reads the file, increments the current `attempts` (0 if absent) by 1, sets `last_error`, and writes the file back. Returns the new count.
   - `last_error` value: `reason` with every `\r` and `\n` replaced by a space, trimmed, truncated to at most 300 runes (append `…` when truncated), written with `vault.QuoteYAMLValue` so quotes and colons are safe. (`inbox` may import `internal/vault`; `vault` does not import `inbox`. If an import cycle appears, copy the quoting rule instead.)
   - Frontmatter handling:
     - File has frontmatter (`---` first line … `\n---`): keep every line except top-level `attempts:` and `last_error:` lines, in order; append `attempts: <n>` and `last_error: <quoted>` as the last frontmatter lines. Indented lines (e.g. `- tag` under `tags:`) are never removed.
     - No frontmatter: prepend `---\nattempts: <n>\nlast_error: <quoted>\n---\n\n` and keep the original content unchanged after it.
   - Everything after the closing `---` (the URL body) is kept byte-for-byte, except that CRLF line endings in the file are normalised to LF.
   - Write atomically: write to a temp file in the same directory whose name does **not** end in `.md` (e.g. `.<name>.tmp`), then `os.Rename` over the original, so a concurrent `Scan` never sees a half-written file. Keep the original file mode `0o644`.
   - After the rewrite, `Scan` returns the same `URL`, `Title` and `Tags` as before plus the new `Attempts`.
4. `MoveToFailed(path string) (newPath string, err error)`:
   - Creates `<dir of path>/failed/` (`0o755`) if missing and renames the file to `failed/<same basename>`.
   - If that name exists, use `<stem>-2.md`, `<stem>-3.md`, … (first free). Never overwrite.
5. `Scan` and `ScanNext` already skip directories (`entry.IsDir()` in `parseEntry`), so `inbox/failed/` is never processed. Pin this with a test; do not add recursion.
6. Update the `Delete` doc comment only if needed; `Delete` is unchanged.

## Edge cases

- Jina 500 / 429 / timeout / connection refused → one failed attempt each cycle; after 5 cycles the file moves to `inbox/failed/`.
- 200 with "You've been blocked by network security" → rule 2, failed attempt.
- 200 with an empty body or `Title: x\n\nURL Source: y\n\nMarkdown Content:\n` → rule 1.
- 200 with a 10 KB article that mentions "captcha" once → passes (above the 2,000 cap).
- 200 with a long tutorial whose code is all inside ```` ``` ```` fences → passes rule 3.
- 200 with 279 lines of unfenced JavaScript (devpod polyfill) → rule 3.
- Inbox file `https://example.com/a\n` (no frontmatter) fails once → file becomes frontmatter (`attempts: 1`, `last_error`) + blank line + the URL; `Title` still comes from the filename.
- Raindrop-style file with `title:` and a `tags:` list fails → title and tags still parse identically; only `attempts`/`last_error` change.
- File already has `attempts: 3` and an old `last_error` → becomes `attempts: 4` with the new `last_error`; no duplicate keys.
- `attempts: banana` → treated as 0, written back as `attempts: 1`.
- `last_error` containing newlines, quotes, `:` or 2 KB of text → one line, ≤ 300 runes + `…`, valid quoted YAML.
- User moves a parked file back with `attempts: 5` → one more scrape; on failure it is parked again. With `attempts: 0` or no `attempts` line it gets 5 tries.
- `inbox/failed/foo.md` exists and `inbox/foo.md` is parked → `inbox/failed/foo-2.md`.
- Shutdown (context cancelled) mid-scrape → no attempt recorded, file untouched.
- Enrichment backend returns 402 after a good scrape → cycle stops, `attempts` unchanged, no raw page written (enrich runs after `WriteRaw` today — see note below).
- Two items in the inbox, the first scrape fails → the second is still processed in the same cycle.

Note: `WriteRaw` runs before `Enrich` today, so an `ErrBackendUnavailable` after a good scrape leaves a raw page behind (existing behaviour, not changed here; the next successful run overwrites it).

## Tests (spec for the test-writer)

Regression tests (pinned by issue #115):

- `cmd/main_test.go` — `TestIssue115_ScrapeFailureKeepsInboxItem`, table-driven with two cases, each using its own Jina `httptest` stub and the normal enrichment stub:
  - `"jina 500"`: stub returns HTTP 500.
  - `"200 block page"`: stub returns 200 with body `You've been blocked by network security.\n\nTo continue, log in to your Reddit account or use your developer token`.
  - After one `processInbox` with inbox file `a.md` = `https://example.com/a\n`: the file still exists in `inbox/`; `raw/` and `wiki/` contain no page for it; `db.IsProcessedByURL(vault.NormalizeURL("https://example.com/a"))` is false; re-scanning the inbox gives `Attempts == 1` and a non-empty `last_error` in the file.
- `internal/scraper/jina_test.go` (new file) — `TestIssue115_JunkBodyIsNotOK`, table-driven through `Scrape` with an `httptest` Jina stub returning 200 and: empty body; whitespace only; `# Title\n\nshort`; the Reddit block text above; a Cloudflare page containing `Just a moment...` padded to ~800 chars; `Vercel Security Checkpoint` page; a ~500-char page containing `Please complete the CAPTCHA`; Jina's `Warning: Target URL returned error 403: Forbidden` header with ~300 chars; 40 lines of unfenced JavaScript ending in `;`/`{`/`}`. Each: `result.OK == false`, `err != nil`, `errors.Is(err, scraper.ErrScrapeFailed)`.
- `cmd/main_test.go` — `TestIssue115_RetryCapMovesToFailed`: Jina stub returns 500; run `processInbox` 5 times (new `failedPaths` each call, as in real cycles). After runs 1–4 the file is in `inbox/` with `attempts: 1..4`; after run 5 it is at `inbox/failed/a.md`, not in `inbox/`, no raw/wiki page, URL not processed. A 6th run does not touch it.

Further tests:

- `internal/scraper/jina_test.go`:
  - `TestScrape_ValidContentIsOK`: a ≥ 2,000-char article that mentions "captcha" → OK, content returned unchanged; a tutorial with 40 lines of code inside a fence plus prose → OK; a 250-char plain paragraph → OK (just above rule 1).
  - `TestScrape_FailuresWrapErrScrapeFailed`: 500, 404, 429, closed server (connection refused), `ftp://` URL → `OK == false` (non-nil result), `errors.Is(err, ErrScrapeFailed)`.
  - `TestScrape_CancelledContext`: cancelled ctx → `errors.Is(err, context.Canceled)`.
- `internal/scraper/youtube_test.go`: Supadata 500, 206, failed job, and an empty transcript (`content: ""`) each → `errors.Is(err, ErrScrapeFailed)`; a short non-empty transcript (`"youtube transcript"`) is still OK (no length rule for YouTube).
- `internal/inbox/inbox_test.go`:
  - `TestRecordFailure_NoFrontmatter`, `TestRecordFailure_PreservesTitleTagsAndURL` (Raindrop format from `raindrop.formatInboxFile`: compare `Scan` output before/after), `TestRecordFailure_IncrementsAndReplaces` (no duplicate keys), `TestRecordFailure_SingleLineTruncatedQuoted`, `TestRecordFailure_InvalidAttemptsTreatedAsZero`, `TestRecordFailure_CRLF`.
  - `TestScan_ParsesAttempts` (missing → 0, `3` → 3, `x` → 0, `-1` → 0, indented `attempts:` ignored).
  - `TestScan_IgnoresFailedDir`: `inbox/failed/x.md` with a valid URL is returned by neither `Scan` nor `ScanNext`.
  - `TestMoveToFailed_CreatesDir`, `TestMoveToFailed_NameCollision`.
- `cmd/main_test.go`:
  - `TestIssue115_ScrapeFailureDoesNotStopCycle`: two inbox items, Jina stub fails for the first URL only → second is processed and deleted, first stays with `attempts: 1`.
  - `TestIssue115_BackendUnavailableDoesNotCountAttempt`: good scrape, enrichment stub returns 402 → file has no `attempts` key (unchanged bytes).

Existing tests to adjust (fixtures only, never assertions): the Jina stubs that return short bodies now fail rule 1. Lengthen their bodies to a realistic ≥ 200-char article, keeping the same heading so content assertions still hold. Known: `setupTestEnv` in `cmd/main_test.go` (`# Scraped Content\n\nSome content here.`), `TestScrape_YouTubeWithoutClient` and `TestScrape_NonYouTubeUsesJina` in `internal/scraper/youtube_test.go`. Find the rest with `grep -rn 'SetBaseURL' cmd/ internal/scraper/`. Where a test asserts exact content equality, update the expected constant to the same new body.

## Docs

- `CONTEXT.md` and ADR-005 Status: exactly as in the notes committed with this plan.
- `README.md`:
  - Features → **Inbox** bullet: add "A URL that can't be scraped stays in the inbox and is retried; after 5 failed attempts it moves to `inbox/failed/` with the last error in its frontmatter."
  - Vault structure tree: add `│   └── failed/   # Inbox items whose scrape failed 5 times (move back to retry)` under `inbox/`.
- `CLAUDE.md`:
  - Pipeline: after `scraper.Scrape(url)` add a line `│    on ErrScrapeFailed: inbox.RecordFailure() → attempts++, after 5 inbox.MoveToFailed()`; keep `inbox.Delete()` for success.
  - Key Interfaces: `scraper.Scraper` entry gains "Returns an error wrapping `scraper.ErrScrapeFailed` (and `OK=false`) for an error, non-200, or junk body (too short, block page, script code); never a stub." Add `inbox.RecordFailure` and `inbox.MoveToFailed` entries next to `inbox.Delete`.
  - Common Gotchas: add "**Failed scrapes are never stubbed** — a scrape failure keeps the inbox item (ADR-032); only `ErrScrapeFailed` counts `attempts`."
- Release note line (for the PR body): existing `scrape-error` wiki pages are not touched; to retry them, drop their URLs into `inbox/` again.

## Acceptance criteria

- [ ] `grep -rn buildFallbackContent cmd/` returns nothing.
- [ ] `go test ./cmd/ ./internal/scraper/ ./internal/inbox/ -run 'Issue115|RecordFailure|MoveToFailed|ParsesAttempts|IgnoresFailedDir'` passes.
- [ ] With a Jina stub returning 500, an inbox item survives 4 cycles with growing `attempts` and is in `inbox/failed/` after the 5th; no raw or wiki page exists.
- [ ] Opening a failed inbox item in Obsidian shows `attempts` and a one-line `last_error` in Properties; title and tags are unchanged.
- [ ] `mise run lint` and `mise run test` pass.
- [ ] `CONTEXT.md`, ADR-005, `README.md` and `CLAUDE.md` updated as listed.

## Commit

`fix: keep inbox item on failed or junk scrape instead of writing a stub`. The PR body says `Fixes #115`: this PR removes the bug itself (stub pages, URL never retried). PRs B, C and D are improvements and use `Refs #115`.
