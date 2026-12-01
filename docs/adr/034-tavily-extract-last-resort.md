# 034 — Tavily Extract as an Optional Last Scrape Step (amends ADR-033)

## Status

Accepted (amends ADR-033 "Scraper fallback chain")

## Context

ADR-033's free chain (GitHub README, Jina, direct + go-trafilatura, Wayback) covered 11 of 11 failing URLs in the #115 test, but Wayback has no snapshot for new or obscure pages (2 of 5 GitHub repos had none). Tavily's Extract API also got 11 of 11 at 2 credits, with lower quality (missing README lines, navigation chrome). Some users already hold a Tavily key. ADR-024 keeps web *search* out of LucidVault; this is page extraction inside the scraper, not a search tool for agents.

## Decision

When `TAVILY_API_KEY` is set, Tavily Extract (`extract_depth: basic`) runs as the last step of the scrape chain, after Wayback; when it is unset the step is skipped.

## Rejected

- **Tavily earlier in the chain.** Its output was lower quality than Jina, direct extraction and Wayback in the test, and each call costs credits; it only earns its place where everything free has failed.
- **`extract_depth: advanced`.** Costs more credits per URL; basic already got 11 of 11.
- **Treating a bad Tavily key like `ErrBackendUnavailable` (stop the cycle).** Tavily is a last resort, not a required backend; a 401 is one more step reason in the scrape error (logged at WARN; `last_error`'s 300-rune cap may truncate it, since Tavily's reason comes last), and the free steps keep working.
- **A generic "paid extractor" setting (`EXTRACT_PROVIDER`).** One optional provider does not justify an abstraction; a second one would.
- **Amending ADR-033 in place.** The ADR format here has no addendum convention; a short ADR keeps ADR-033 as accepted.

## Consequences

- One more optional secret and outbound host (`api.tavily.com`). Unset by default, so default installs make no Tavily calls and spend no credits.
- Credits are only spent on URLs that every free step failed on; a permanently broken URL costs at most 5 Extract calls before ADR-032 parks it (the #115 test used 2 credits for 11 URLs at basic depth).
- `Result.Source` gains `tavily`.
- Not a web search provider for agents: ADR-024 is unchanged; `AGENTS.md` never names Tavily.
- Verify with: `grep -rn 'api.tavily.com' internal/scraper` shows one base URL value; with `TAVILY_API_KEY` unset, `go test ./internal/scraper/ -run Tavily` shows the stub receives no request; `grep -rni tavily internal/agentsmd --exclude='*_test.go'` returns nothing (the excluded test file asserts Tavily is never named in generated AGENTS.md).
