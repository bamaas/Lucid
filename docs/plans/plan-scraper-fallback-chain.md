# Plan: Scraper Fallback Chain

See `docs/adr/033-scraper-fallback-chain.md` (amends ADR-005, confirms ADR-002) and `docs/adr/032-scrape-failure-keeps-inbox-item.md`. Glossary: **Scraping**, **Scrape Chain**, **Scrape Source**, **Failed Scrape** in `CONTEXT.md`. Issue: #115 (option B). Starts after PR A (ADR-032) is on `main`.

## Goal

A web page that Jina cannot read (block page, polyfill, rate limit, outage) is fetched another way before the item counts a failed attempt. In the #115 test this chain covered 11 of 11 failing URLs.

## Scope

In:

- Four steps inside `scraper.Scrape` for non-YouTube URLs: GitHub README API, Jina, direct GET + go-trafilatura, Wayback CDX snapshot + go-trafilatura.
- `Result.Source`.
- An address guard for the direct fetch.
- Dependency `github.com/markusmobius/go-trafilatura`.
- Docs.

Out:

- Tavily (PR D, ADR-034).
- `GITHUB_TOKEN` (ADR-033 Rejected).
- Reddit `.json`, site-specific APIs other than GitHub.
- HTML-to-markdown conversion of go-trafilatura output.
- Changing ADR-032's content-check values or retry cap.
- Parallel steps; the chain is sequential.

## Requirements

### 1. Structure (`internal/scraper`)

1. One small type per step, all with the same shape, e.g.

   ```go
   type step struct {
       name  string                                              // "github", "jina", "direct", "wayback"
       fetch func(ctx context.Context, targetURL string) (string, error)
   }
   ```

   A step returns `("", errSkip)` (unexported sentinel) when it does not apply to the URL (only GitHub does this). Each step lives in its own file: `github.go`, `jina.go` (existing), `direct.go`, `wayback.go`, plus `extract.go` for the shared go-trafilatura helper and `chain.go` for the loop.
2. `Scrape(ctx, url)`:
   - YouTube with a configured `YouTubeClient` → unchanged (ADR-032 behaviour), `Source = "supadata"`.
   - Invalid URL or non-http(s) scheme → `ErrScrapeFailed` immediately, no step runs.
   - Otherwise run the steps in order. For each step: call `fetch`; skip on `errSkip`; on error record `"<name>: <reason>"`; on content run ADR-032's `checkContent`; on a check failure record `"<name>: <check reason>"`; on success return `&Result{Content: c, OK: true, Source: name}, nil` and `slog.Info("scraped", "url", url, "source", name)`.
   - Stop and return immediately when `ctx.Err() != nil` (shutdown must not walk the rest of the chain).
   - All steps failed → `&Result{OK: false}` and `fmt.Errorf("%w for %s: %s", ErrScrapeFailed, url, strings.Join(reasons, "; "))`, e.g. `scrape failed for https://x/y: jina: block page detected ("captcha"); direct: HTTP 403; wayback: no snapshot`. Skipped steps are not listed.
   - Log each failed step at `DEBUG` (`"scrape step failed", "url", "step", "reason"`); the final error is what `processInbox` logs and writes to `last_error`.
3. `Result` gains `Source string`. Nothing outside `internal/scraper` has to read it in this PR.
4. Test hooks (exported setters, same style as `SetBaseURL`):
   - `SetBaseURL(u)` — Jina, unchanged.
   - `SetGitHubBaseURL(u)` — default `https://api.github.com`.
   - `SetWaybackBaseURL(u)` — default `https://web.archive.org`.
   - `SetDirectClient(c *http.Client)` — replaces the guarded client used by the direct step (tests pass a plain client or one with a stub `RoundTripper`).
   - `SetWaybackClient(c *http.Client)` is **not** needed: Wayback requests go to `waybackBaseURL`, which tests point at an `httptest` server; the Wayback step uses the ordinary (unguarded) client because its host is fixed.
5. Every HTTP response body is read through `io.LimitReader(…, maxResponseBytes)` (10 MB). Every step uses a client with a 30 s timeout (same as Jina today).

### 2. Step 1 — GitHub README (`github.go`)

1. Applies only when the host is `github.com` or `www.github.com` (case-insensitive) and the path is exactly `/<owner>/<repo>` with an optional trailing `/` (and no query that changes the page — ignore query and fragment). `owner` and `repo` must be non-empty and not one of GitHub's reserved first segments that are not users: `orgs`, `topics`, `features`, `marketplace`, `settings`, `login`, `explore`, `sponsors`, `about`, `pricing`, `search`, `collections`, `trending`, `enterprise`. Strip a trailing `.git` from `repo`. Anything else → `errSkip` (falls to Jina).
2. `GET {githubBaseURL}/repos/<owner>/<repo>/readme` with `Accept: application/vnd.github.raw` and `User-Agent: LucidVault` (GitHub rejects requests without a User-Agent). No `Authorization`.
3. 200 → body is the raw README markdown; prepend `# <owner>/<repo>\n\n` so the Raw Page names the repo even when the README has no heading. Other status → error `HTTP <code>` (404 = no README, 403/429 = rate limit; both fall to Jina).

### 3. Step 2 — Jina (`jina.go`)

Unchanged from PR A (and PR C's `Authorization` header if merged). A non-200, transport error or junk body now means "try the next step" instead of "fail the scrape".

### 4. Step 3 — Direct fetch + go-trafilatura (`direct.go`, `extract.go`)

1. `GET <url>` with headers `User-Agent: Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36`, `Accept: text/html,application/xhtml+xml;q=0.9,*/*;q=0.8`, `Accept-Language: en-US,en;q=0.9`. Define the UA as one constant; the exact Chrome version is not important.
2. Non-200 → `HTTP <code>`. `Content-Type` that does not contain `html` → `not HTML (<type>)` (PDFs, images, JSON are left to Jina / Wayback).
3. Extraction (`extract.go`, shared with Wayback): `trafilatura.Extract(bytes.NewReader(body), trafilatura.Options{EnableFallback: true, ExcludeComments: true, OriginalURL: parsedURL})` and return `result.ContentText`. Prepend `# <result.Metadata.Title>\n\n` when the title is non-empty. Extraction error or empty text → `no content extracted`. Verify field names against the module's current API with `go doc github.com/markusmobius/go-trafilatura Options` before coding (the issue's test used "v2" of the API; use whatever the latest tagged module exports — if the module path has a `/v2` suffix, use it).
4. **Address guard** (security, not optional): the default direct client uses a `net.Dialer` whose `Control` func (or a custom `DialContext`) rejects a connection when the resolved IP `IsLoopback()`, `IsPrivate()`, `IsLinkLocalUnicast()`, `IsLinkLocalMulticast()`, `IsUnspecified()`, or is in `100.64.0.0/10` (CGNAT) → error `refused private address <ip>`. Because the check happens at dial time it also covers redirects and DNS that points a public name at a private IP. Cap redirects at 5 (`CheckRedirect`). Reason: inbox items can be written by an MCP client (ADR-016); without the guard an inbox URL like `http://169.254.169.254/` or `http://couchdb:5984/` would copy an internal response into the vault.

### 5. Step 4 — Wayback snapshot + go-trafilatura (`wayback.go`)

1. `GET {waybackBaseURL}/cdx/search/cdx?output=json&limit=-1&filter=statuscode:200&fl=timestamp&url=<url.QueryEscape(target)>`.
2. Response is JSON `[["timestamp"],["20250101123456"]]` (header row, then one row). Non-200, invalid JSON, or fewer than 2 rows → `no snapshot`. Use the last row's first field as `ts`; it must be 14 digits, else `no snapshot`.
3. `GET {waybackBaseURL}/web/<ts>id_/<target>` (target appended as-is, not escaped — that is the Wayback URL format). The `id_` suffix returns the original bytes without the Wayback toolbar.
4. Non-200 → `snapshot HTTP <code>`; non-HTML content type → `not HTML`; then `extract.go` as in step 3.

### 6. Dependency

- `go get github.com/markusmobius/go-trafilatura@latest`; `go mod tidy`.
- Confirm pure Go: `CGO_ENABLED=0 go build ./...` and `mise run build:image` succeed. If the module (or a transitive dependency) needs CGO, stop and flag it — ADR-002 would not hold.
- Run `mise run lint` (includes `govulncheck`) and note the binary size change in the PR body.

## Edge cases

- `https://github.com/charmbracelet/bubbletea` → GitHub step, `Source = "github"`, Jina never called.
- `https://github.com/charmbracelet/bubbletea/issues/12`, `https://github.com/orgs/x`, `https://gist.github.com/...` → GitHub step skipped, Jina first.
- GitHub repo with no README (404) or rate-limited (403) → Jina, then the rest.
- Tiny README (< 200 chars) → fails the content check, falls to Jina.
- Reddit block page from Jina → direct (empty extraction) → Wayback → `Source = "wayback"`.
- devpod.sh polyfill from Jina → rejected by the script rule → direct → `Source = "direct"`.
- Medium 403 on direct after Jina failed → Wayback.
- A PDF URL where Jina fails → direct says `not HTML` → Wayback `not HTML` → `ErrScrapeFailed` listing all three.
- `http://127.0.0.1:8080/x`, `http://localhost/`, `http://10.0.0.5/`, a public name resolving to `192.168.1.1`, or a redirect to any of them → direct step refuses; other steps still run (Jina and Wayback can't reach the private address either).
- Wayback CDX returns `[]` → `no snapshot`.
- Context cancelled during step 2 → return at once with a context error; steps 3–4 never run.
- All four fail → one error naming every step; ADR-032 counts one attempt.

## Tests (spec for the test-writer)

All with `httptest` servers and the setters; no real network. The test-writer only knows the public API (`New`, setters, `Scrape`, `Result`, `ErrScrapeFailed`).

`internal/scraper/chain_test.go`:

- `TestChain_JinaSuccessStopsChain`: Jina returns a valid article → `Source == "jina"`; direct client's `RoundTripper` and Wayback server record zero calls.
- `TestChain_GitHubRepoUsesReadme`: target `https://github.com/owner/repo` with the GitHub base URL set to a stub that expects path `/repos/owner/repo/readme` and header `Accept: application/vnd.github.raw` and returns a ≥ 200-char README → `Source == "github"`, content contains `# owner/repo` and the README; Jina stub called 0 times.
- `TestChain_GitHubNonRepoURLSkipsGitHub`: `https://github.com/owner/repo/issues/1`, `https://github.com/orgs/x`, `https://github.com/owner` → GitHub stub called 0 times.
- `TestChain_GitHubFailureFallsToJina`: GitHub stub 404 → `Source == "jina"`.
- `TestChain_JinaJunkFallsToDirect`: Jina returns the Reddit block page; direct client returns an HTML article (`<html><head><title>T</title></head><body><article><p>…≥ 600 chars of prose…</p></article></body></html>`, `Content-Type: text/html`) → `Source == "direct"`, content contains a sentence from the article.
- `TestChain_DirectFailureFallsToWayback`: Jina 500, direct 403; Wayback stub serves the CDX JSON (assert query has `output=json`, `limit=-1`, `filter=statuscode:200`, `fl=timestamp`, `url=<target>`) and the snapshot at `/web/20250101123456id_/<target>` → `Source == "wayback"`.
- `TestChain_AllFailListsEveryStep`: Jina 500, direct 403, CDX `[]` → `OK == false`, `errors.Is(err, ErrScrapeFailed)`, message contains `jina:`, `direct:`, `wayback:`.
- `TestChain_DirectRejectsNonHTML`: direct returns `application/pdf` → reason contains `not HTML`, chain continues.
- `TestChain_CancelledContextStops`: ctx cancelled → `errors.Is(err, context.Canceled)`, Wayback stub called 0 times.
- `TestChain_YouTubeSkipsChain`: YouTube URL with a `YouTubeClient` → `Source == "supadata"`, no chain step called.
- `TestDirect_RefusesPrivateAddress`: with the **default** (guarded) client — i.e. do not call `SetDirectClient` — and Jina/Wayback stubs failing, scraping an `httptest` URL (`127.0.0.1`) → error message contains `direct:` and `private address`; the `httptest` handler is never hit.

Existing tests: ADR-032's tests (`TestIssue115_*`) must keep passing unchanged. Update `setupTestEnv` in `cmd/main_test.go` (and any scraper test that expects a failure) so the extra steps fail offline: point `SetGitHubBaseURL` and `SetWaybackBaseURL` at an `httptest` server that returns 404, and `SetDirectClient` at a client whose `RoundTripper` returns an error. Do not change assertions.

## Docs

- `CONTEXT.md` and ADR-005 Status: exactly as in the notes committed with this plan.
- `CLAUDE.md`:
  - Pipeline line: `scraper.Scrape(url) → content (YouTube: Supadata; else chain: GitHub README → Jina → direct+go-trafilatura → Wayback+go-trafilatura)`.
  - Project Structure: `internal/scraper/ — Scraper (fallback chain: GitHub README API, Jina Reader, direct + go-trafilatura, Wayback; Supadata YouTube transcripts)`.
  - Key Interfaces `scraper.Scraper`: "Tries GitHub README (repo roots) → Jina → direct GET + go-trafilatura → Wayback snapshot + go-trafilatura; first result passing the content check wins (`Result.Source` names it); all fail → `ErrScrapeFailed` listing each step. YouTube URLs go to `YouTubeClient` (Supadata)."
  - Common Gotchas: add "**Direct fetch refuses private addresses** — the direct step dials only public IPs (ADR-033); tests inject a client with `SetDirectClient`." Update the Jina gotcha to mention the other hosts (`api.github.com`, `web.archive.org`, the site itself).
- `README.md`:
  - Features → Inbox bullet: "…scraped (Jina Reader, with GitHub README, direct extraction and the Wayback Machine as fallbacks)…".
  - Tech stack row "Web scraping": `Jina Reader, go-trafilatura (direct + Wayback Machine fallback), GitHub README API, Supadata (YouTube)`.
  - `SUPADATA_API_KEY` row: "routed to Supadata instead of the web scraper" (it currently says "instead of Jina").

## Acceptance criteria

- [ ] `grep -n go-trafilatura go.mod` shows the dependency; `CGO_ENABLED=0 go build ./...` and `mise run build:image` succeed.
- [ ] `go test ./internal/scraper/ -run 'Chain|Direct'` passes with no network access (run once with networking disabled, e.g. `unshare -rn go test ./internal/scraper/`, if available).
- [ ] Manual check against the 11 URLs from #115 (one-off, results in the PR body): each gets content, and the log names the source.
- [ ] `TestIssue115_*` from PR A still pass unchanged.
- [ ] `mise run lint` (incl. govulncheck) and `mise run test` pass.
- [ ] Docs updated as listed.

## Commit

`feat: scraper fallback chain (GitHub README, direct + go-trafilatura, Wayback)` (`Refs #115`).
