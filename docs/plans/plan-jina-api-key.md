# Plan: Optional `JINA_API_KEY`

No ADR: this adds an optional credential to an existing dependency (ADR-005) and follows the `SUPADATA_API_KEY` / `ENRICH_API_KEY` pattern. Issue: #115 (option C).

## Goal

Users with a (free) Jina API key get Jina's keyed rate limit instead of the keyless ~20 requests per minute, which caused most of the transient scrape failures in #115. Without a key nothing changes.

## Scope

In:

- `JINA_API_KEY` env var, read in `loadConfig`, passed to the scraper.
- `Authorization: Bearer <key>` on requests to `r.jina.ai` when the key is set.
- Docs and deployment files.

Out:

- Any other Jina header (`X-Engine`, `X-Timeout`, `X-Remove-Selector`): tested in #115, no gain.
- Changing the Jina client timeout (30 s) or `ResponseHeaderTimeout` (10 s). Nothing in #115 shows a timeout failure; revisit only with evidence.
- Treating a bad Jina key specially. A 401/403 from Jina is an ordinary scrape failure (with PR A: `ErrScrapeFailed`, counted as an attempt); the status code shows up in `last_error`.

## Requirements

1. `loadConfig` reads `JINA_API_KEY` and trims surrounding whitespace. Whitespace-only counts as unset. New `config` field `jinaAPIKey`.
2. `internal/scraper`: add `func (s *Scraper) SetJinaAPIKey(key string)`, same style as `YouTubeClient.SetLang` (doc comment: empty means keyless). Store it on `Scraper`.
3. `Scrape` sets `Authorization: Bearer <key>` on the Jina request only when the key is non-empty. No other header changes; `Accept: text/markdown` stays.
4. `main` calls `sc.SetJinaAPIKey(cfg.jinaAPIKey)` right after `scraper.New()`, and logs `slog.Info("jina api key configured")` when it is non-empty. Never log the key or any part of it.
5. The key is never put in an error message, `last_error`, or the request URL.
6. If PR A has merged first, keep its behaviour unchanged; this PR only adds the header.

## Edge cases

- `JINA_API_KEY="  "` → keyless, no header, no log line.
- `JINA_API_KEY=" jina_abc "` → header `Authorization: Bearer jina_abc`.
- YouTube URLs routed to Supadata → no Jina call, key unused.
- Jina returns 401 for a revoked key → normal scrape failure; the message contains `401`, not the key.

## Tests (spec for the test-writer)

- `internal/scraper/jina_test.go` (create it if PR A has not merged yet):
  - `TestScrape_JinaAPIKeySendsBearer`: `SetJinaAPIKey("k123")`, stub records the `Authorization` header → equals `Bearer k123`.
  - `TestScrape_NoJinaAPIKeyNoAuthHeader`: no setter call, and `SetJinaAPIKey("")` → request has no `Authorization` header at all.
- `cmd/main_test.go` (`loadConfig` tests, same style as the `SUPADATA_LANG` / `CLAUDE_MD_VAULT_PATH` ones):
  - unset → `cfg.jinaAPIKey == ""`; `"   "` → `""`; `" abc "` → `"abc"`.
- Stub response bodies must be realistic article length (≥ 200 chars) so the tests also pass once PR A's content check is on main.

## Docs and deployment files

- `README.md` env table, right after `SUPADATA_LANG`: `| \`JINA_API_KEY\` | No | - | [Jina Reader](https://jina.ai/reader/) API key. Raises the rate limit above the keyless ~20 requests/minute; sent as \`Authorization: Bearer\`. Leave unset to scrape keyless. |`
- `CLAUDE.md` Environment Variables, after `SUPADATA_LANG`: `JINA_API_KEY — (optional, default: empty) Jina Reader API key, sent as Authorization: Bearer to r.jina.ai via Scraper.SetJinaAPIKey. Empty scrapes keyless (~20 RPM). Trimmed; whitespace-only is unset.` Also update the **Jina Reader rate limits** gotcha: "set `JINA_API_KEY` for a higher limit".
- `.env.example` Optional block: `# JINA_API_KEY=                        # higher Jina Reader rate limit (free key at jina.ai)`.
- `docker-compose.yml`: `- JINA_API_KEY=${JINA_API_KEY:-}` after `SUPADATA_LANG`.
- `docs/guides/simple-setup.md`: no change (it lists only required vars plus Raindrop).

## Acceptance criteria

- [ ] With `JINA_API_KEY` set, a request captured by an `httptest` stub carries `Authorization: Bearer <key>`; without it, no `Authorization` header.
- [ ] `grep -rn JINA_API_KEY README.md CLAUDE.md .env.example docker-compose.yml cmd/main.go` shows each file.
- [ ] No log line or error contains the key (`grep -n 'jinaAPIKey' cmd/main.go` shows no `slog` argument with it).
- [ ] `mise run lint` and `mise run test` pass.

## Commit

`feat: optional JINA_API_KEY for a higher Jina Reader rate limit` (`Refs #115`). Expect a small merge conflict with PR A in `internal/scraper/jina.go` and the docs env lists; whichever lands second merges `origin/main` and resolves it.
