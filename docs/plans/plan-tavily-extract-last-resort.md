# Plan: Tavily Extract as Optional Last Scrape Step

See `docs/adr/034-tavily-extract-last-resort.md` (amends ADR-033). Glossary: **Scrape Chain**, **Scrape Source** in `CONTEXT.md`. Issue: #115 (option D). Starts after PR B (ADR-033) is on `main`.

**Reconciled against what PR B actually shipped** (this plan was written before B merged):

- The chain lives in `internal/scraper/chain.go`. A step is `type step struct { name string; fetch func(ctx context.Context, targetURL string) (string, error) }`; `(*Scraper).steps()` returns `[]step{github, jina, direct, wayback}` in order. Tavily is a fifth entry appended to that slice.
- `errSkip` (a chain step that does not apply) already exists in `internal/scraper/errors.go`, alongside `ErrScrapeFailed`. No new sentinel needed — reuse it exactly as named.
- `Scraper` (struct + `New()` + the other `Set*` setters: `SetBaseURL`, `SetGitHubBaseURL`, `SetWaybackBaseURL`, `SetDirectClient`, `SetJinaAPIKey`) lives in `internal/scraper/extract.go`, not `tavily.go`. Add `tavilyAPIKey`/`tavilyBaseURL` fields and `SetTavilyAPIKey`/`SetTavilyBaseURL` there, in the same style, and default `tavilyBaseURL` in `New()`. `tavily.go` holds only `fetchTavily` and its request/response types.
- `Result` (also in `extract.go`) has `Source string` with a doc comment listing every valid value (`"github", "jina", "direct", "wayback", "supadata"`) — extend it to include `"tavily"`.
- `chain.go`'s `steps()` doc comment ("GitHub README (repo roots only) → Jina Reader → direct fetch → Wayback snapshot") needs the same addition.
- `maxResponseBytes` (10 MB) is already defined in `extract.go`; reuse it for the Tavily response body, same as every other step.

## Goal

Users who set `TAVILY_API_KEY` get one paid last try for a page that every free step failed on. Users who don't set it see no change and no Tavily calls.

## Scope

In:

- `TAVILY_API_KEY` env var, `loadConfig` wiring.
- A `tavily` step appended after `wayback` in the scrape chain.
- Docs and deployment files.

Out:

- `extract_depth: advanced`, `query`/`chunks_per_source`, images, batching several URLs per call.
- Any Tavily search tool or `AGENTS.md` mention (ADR-024).
- Stopping the cycle on a bad key.

## API shape (verified 2026-11-27 against <https://docs.tavily.com/documentation/api-reference/endpoint/extract>; re-check before coding)

Request:

```http
POST https://api.tavily.com/extract
Authorization: Bearer <TAVILY_API_KEY>
Content-Type: application/json

{"urls": "<target url>", "extract_depth": "basic", "format": "markdown"}
```

Response 200 (per-URL failures also come back as 200 — check both arrays):

```json
{
  "results": [{"url": "https://example.com/article", "raw_content": "…", "images": []}],
  "failed_results": [{"url": "https://example.com/unavailable", "error": "Failed to retrieve content"}],
  "response_time": 0.5,
  "request_id": "…"
}
```

## Requirements

1. `loadConfig` reads `TAVILY_API_KEY`, trims it; whitespace-only = unset. New `config` field `tavilyAPIKey`.
2. `internal/scraper`:
   - `SetTavilyAPIKey(key string)` — empty means the step is skipped (returns ADR-033's `errSkip`, so it is not listed in the failure reasons).
   - `SetTavilyBaseURL(u string)` — default `https://api.tavily.com` (test hook, same style as the other setters).
   - New file `tavily.go` with the step; appended to the chain after `wayback`. `Source = "tavily"`.
3. Step behaviour:
   - Request exactly as in "API shape" (`urls` as a single string), JSON-encoded with `encoding/json`, 30 s client timeout, response read through `io.LimitReader(…, maxResponseBytes)`.
   - Non-200 → reason `HTTP <code>` (Tavily uses 401 bad key, 429 rate limit, 432/433 plan or usage limit). Never include the key or the request headers in the reason.
   - 200 → use the first `results` entry with a non-empty `raw_content`; none (empty `results`, or the URL only in `failed_results`) → reason `no content` plus the first `failed_results[].error` if present, truncated to 200 chars.
   - The content goes through ADR-032's `checkContent` like every other step.
4. `main`: `sc.SetTavilyAPIKey(cfg.tavilyAPIKey)`; when non-empty, `slog.Info("tavily extract enabled as last scrape step")`. Never log the key.
5. Order and stopping rules from ADR-033 are unchanged: Tavily only runs when GitHub (if applicable), Jina, direct and Wayback all failed, and never after a cancelled context.

## Edge cases

- Key unset → no request to Tavily ever; failure message identical to PR B's (no `tavily:` part).
- Key set, Jina succeeds → Tavily not called (no credits spent).
- Key set, all free steps fail, Tavily 200 with content → `Source = "tavily"`, item processed.
- Key set, Tavily 401 → failure message ends with `; tavily: HTTP 401`; ADR-032 counts the attempt.
- Tavily 200 with `results: []` and a `failed_results` entry → `tavily: no content (Failed to retrieve content)`.
- Tavily returns a short or block-page `raw_content` → rejected by the content check.

## Tests (spec for the test-writer)

`internal/scraper/tavily_test.go`, `httptest` only. `chain_test.go` already defines `withOfflineFallbacks(t, sc)` (points `GitHub`/`Wayback` at a 404 stub and `direct` at an always-erroring client) plus helpers `newCountingServer`, `statusHandler`, `bodyHandler`, `roundTripFunc` — reuse them rather than duplicating stub plumbing. `withOfflineFallbacks` does not touch Jina; also point `sc.SetBaseURL(...)` at a `statusHandler(http.StatusInternalServerError)` stub (the existing chain tests' own pattern, e.g. `TestChain_DirectFailureFallsToWayback`) so every step before Tavily fails without a real network call:

- `TestTavily_SkippedWithoutKey`: no key → Tavily stub receives 0 requests; error has no `tavily:`.
- `TestTavily_LastResortSuccess`: key `tk`; stub asserts `POST /extract`, `Authorization: Bearer tk`, `Content-Type: application/json`, body `urls` = target, `extract_depth` = `basic`, `format` = `markdown`; returns a ≥ 200-char `raw_content` → `OK`, `Source == "tavily"`.
- `TestTavily_NotCalledWhenEarlierStepSucceeds`: Jina returns a valid article → Tavily stub 0 requests.
- `TestTavily_HTTPErrorIsStepReason`: 401 → `errors.Is(err, ErrScrapeFailed)`, message contains `tavily: HTTP 401`, does not contain the key.
- `TestTavily_FailedResults`: 200 with empty `results` and one `failed_results` → message contains `tavily: no content`.
- `TestTavily_JunkContentRejected`: `raw_content` = Reddit block text → not OK.

New `cmd/tavily_config_test.go` (mirrors the existing `cmd/jina_config_test.go`, not an edit to `cmd/main_test.go` — `main_test.go` only holds `setupTestEnv` and pipeline-level tests): `TestLoadConfig_TavilyAPIKey` — unset / `"  "` → `""`; `" tk "` → `"tk"`. Optionally mirror `jina_config_test.go`'s `TestNewScraper_LogsKeyConfiguredWithoutLeakingKey`/`TestNewScraper_NoKeyNoLog` pattern for the `"tavily extract enabled as last scrape step"` log line, using `captureLogs` from `cmd/enrich_config_test.go`.

## Docs and deployment files

Both C (`SUPADATA_LANG`) and the Jina API key work (`JINA_API_KEY`) are already on `main`, so these land after the real, current last entries, not hypothetically:

- `README.md` env table (after the `JINA_API_KEY` row, ~line 90): `| \`TAVILY_API_KEY\` | No | - | [Tavily](https://tavily.com) API key. When set, Tavily Extract (basic depth, uses Tavily credits) is tried as the last scrape step, only for URLs every free step failed on. Unset = never called. |`. Features bullet (~line 31, "Jina Reader, with GitHub README, direct extraction and the Wayback Machine as fallbacks"): append "and, if `TAVILY_API_KEY` is set, Tavily Extract". `## Tech stack` "Web scraping" row (~line 198): append `, Tavily Extract (optional)`.
- `CLAUDE.md`: Environment Variables entry, after `JINA_API_KEY` (~line 107): `TAVILY_API_KEY — (optional, default: empty) … via Scraper.SetTavilyAPIKey; see docs/adr/034-tavily-extract-last-resort.md`. Pipeline ASCII diagram (~line 16, `scraper.Scrape(url) → content (YouTube: Supadata; else chain: GitHub README → Jina → direct+go-trafilatura → Wayback+go-trafilatura)`) and Project Structure's `internal/scraper/` line (~line 37) and Key Interfaces' `scraper.Scraper` bullet (~line 60) each gain `→ Tavily (optional)` at the end of the chain description.
- `.env.example` Optional block, after the `JINA_API_KEY` line (~line 18): `# TAVILY_API_KEY=                      # paid last-resort scraper (Tavily Extract)`.
- `docker-compose.yml`: `- TAVILY_API_KEY=${TAVILY_API_KEY:-}` right after `- JINA_API_KEY=${JINA_API_KEY:-}` (~line 23).
- `CONTEXT.md` and ADR-033 Status: already applied in the first commit of this plan (see `CONTEXT.md`'s **Scrape Chain** entry and `docs/adr/033-scraper-fallback-chain.md`'s Status line).

## Acceptance criteria

- [ ] `go test ./internal/scraper/ -run Tavily` passes; with no key the Tavily stub sees no request.
- [ ] `grep -rni tavily internal/agentsmd` returns nothing.
- [ ] Manual: with a real key and a URL that has no Wayback snapshot and blocks Jina and direct fetch, the log shows `source=tavily` (optional; note in PR body if not done).
- [ ] `mise run lint` and `mise run test` pass.
- [ ] Docs updated as listed.

## Commit

`feat: optional Tavily Extract as last scrape step` (`Refs #115`).
