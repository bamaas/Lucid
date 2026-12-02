## v2.3.5 (2026-12-02)

### Fix

- **commands**: /fix and /bug use only owner-authored issue input (#130)

## v2.3.4 (2026-12-02)

### Fix

- **mcpserver**: reject MCP slugs that escape wiki/ or notes/ (#126)

## v2.3.3 (2026-12-02)

### Fix

- **mcpserver**: delete_page resolves note owners and removes the notes/ source (#123)

## v2.3.2 (2026-12-02)

### Fix

- **cmd**: re-enrich preserves Related links and re-syncs edges (#122)

## v2.3.1 (2026-12-01)

### Fix

- **inbox**: handle each inbox item at most once per poll cycle (#121)

## v2.3.0 (2026-12-01)

### Feat

- optional Tavily Extract as last scrape step (#120)

## v2.2.0 (2026-12-01)

### Feat

- scraper fallback chain (GitHub README, direct + go-trafilatura, Wayback) (#119)

## v2.1.1 (2026-12-01)

### Fix

- keep inbox item on failed or junk scrape instead of writing a stub (#118)

## v2.1.0 (2026-12-01)

### Feat

- optional JINA_API_KEY for a higher Jina Reader rate limit (#116)

## v2.0.0 (2026-11-22)

### BREAKING CHANGE

- ENRICH_BASE_URL is now required — the base URL of an
OpenAI-compatible API that /chat/completions is appended to (usually
ending in /v1). Ollama Cloud: https://ollama.com/v1. Self-hosted
Ollama: http://<host>:11434/v1 (Ollama's native root without /v1 does
not work). The deprecated OLLAMA_BASE_URL/OLLAMA_MODEL/OLLAMA_API_KEY
still work as fallbacks (OLLAMA_BASE_URL gets /v1 appended
automatically) and log a deprecation warning; they will be removed in
a future major release.

### Feat

- talk to any OpenAI-compatible enrichment backend (#114)

## v1.0.0 (2026-11-21)

### BREAKING CHANGE

- OLLAMA_MODEL is now required. Installs that never
set it will fail at startup with "OLLAMA_MODEL is required" instead
of silently defaulting to the now-retired qwen3.5. Pick a model from
https://ollama.com/search?c=cloud (or `ollama list` for a self-hosted
server) and set OLLAMA_MODEL before upgrading.

### Feat

- require OLLAMA_MODEL, drop qwen3.5 default (#107)

## v0.27.0 (2026-11-21)

### Feat

- configurable Ollama endpoint and YouTube transcript language (#105)

### Fix

- **deps**: bump go toolchain to 1.26.11 for GO-2026-6859 (#106)

## v0.26.5 (2026-10-23)

### Fix

- **deps**: bump go toolchain to 1.26.10 for stdlib security fixes (#103)

## v0.26.4 (2026-10-02)

### Fix

- **notes**: claim note wiki slugs once, suffix on collision (#101)

## v0.26.3 (2026-10-02)

### Fix

- **notes**: preserve auto-linked ## Related on note wiki rebuild (#100)

## v0.26.2 (2026-10-01)

### Fix

- **mcpserver**: add_note never overwrites an existing note (#98)

## v0.26.1 (2026-09-25)

### Fix

- **claudemd**: guard the CLAUDE.md block against overwrite and emit a host-facing vault path (#88)

## v0.26.0 (2026-07-15)

### Feat

- **mcpserver**: add slug suggestions to not-found errors in related_notes and read_wiki (#84)

## v0.25.0 (2026-07-14)

### Feat

- **mcpserver**: rename search_index to search_wiki and promote to always-on (#83)

## v0.24.1 (2026-07-14)

### Fix

- **vault**: auto-quote YAML frontmatter values containing special characters (#82)

## v0.24.0 (2026-07-01)

### Feat

- **mcpserver**: add edit_page MCP tool for whole-body wiki edits (#76)

## v0.23.0 (2026-06-04)

### Feat

- agent web search strategy (configurable AGENT_WEB_SEARCH_STRATEGY) + CLAUDE.md pointer (#75)

## v0.22.1 (2026-06-03)

### Fix

- **agentsmd**: require the original source URL in vault citations (#74)

## v0.22.0 (2026-06-03)

### Feat

- **mcp**: gate duplicate read tools behind MCP_READ_TOOLS (native-first retrieval) (#73)

## v0.21.0 (2026-06-03)

### Feat

- **agentsmd**: agent-driven retrieval, source attribution & query expansion guidance (#71)

## v0.20.4 (2026-06-03)

### Fix

- **deps**: pin go toolchain to 1.25.11 for stdlib security fixes (#72)

## v0.20.3 (2026-06-01)

### Fix

- docker-compose file user mapping (#69)

## v0.20.2 (2026-05-31)

### Fix

- comprehensive codebase review — 30 bugs, edge cases, and safety issues (#66)

## v0.20.1 (2026-05-31)

### Fix

- add targeted golang skill references to subagent config files (#65)

## v0.20.0 (2026-05-31)

### Feat

- add agent retrieval MCP tools and AGENTS.md generation (#63)

## v0.19.0 (2026-05-31)

### Feat

- add subagent config files with model tiering for deliver pipeline (#64)

## v0.18.0 (2026-05-30)

### Feat

- **hygiene**: add comprehensive vault hygiene system (#60)

## v0.17.0 (2026-05-28)

### Feat

- **commands**: add /grill-with-docs, CONTEXT.md, and planning-first ADR policy (#59)

## v0.16.0 (2026-05-28)

### Feat

- **commands**: add plan decomposition and multi-plan delivery workflow (#58)

## v0.15.0 (2026-05-27)

### Feat

- add Obsidian LiveSync multi-device sync via Docker Compose (#56)

## v0.14.1 (2026-05-27)

### Refactor

- **commands**: delegate work phases to subagents (#55)

## v0.14.0 (2026-05-21)

### Feat

- **mcpserver**: add add_bookmark and add_note MCP tools (#54)

## v0.13.0 (2026-05-20)

### Feat

- **mcpserver**: add MCP server with retrieval primitives (#53)

## v0.12.0 (2026-05-18)

### Feat

- **cmd**: add composable TDD pipeline commands (#52)

## v0.11.1 (2026-05-18)

### Fix

- repair broken golang skill symlinks and auto-init submodules (#51)

## v0.11.0 (2026-05-18)

### Feat

- add --re-fetch flag to force re-syncing bookmarks from external sources (#48) (#50)

## v0.10.3 (2026-05-18)

### Fix

- record bookmark in DB at inbox creation to prevent reappearing items (#47)

## v0.10.2 (2026-05-18)

### Fix

- process inbox items one at a time instead of loading all into memory (#46)

## v0.10.1 (2026-05-18)

### Fix

- use nogroup instead of nobody group in Dockerfile (#45)

## v0.10.0 (2026-05-18)

### Feat

- vault inbox as single processing entry point (#44)

## v0.9.0 (2026-05-17)

### Feat

- auto-tag notes and create wiki copies for all notes (#43)

## v0.8.2 (2026-05-17)

### Fix

- use GITHUB_TOKEN for workflow dispatch trigger (#42)

## v0.8.1 (2026-05-17)

### Fix

- skip release workflow when bump produces no version change (#41)

## v0.8.0 (2026-05-17)

### Feat

- sync bookmark deletions from source to vault (#39)

## v0.7.0 (2026-05-17)

### Feat

- add --re-enrich CLI flag to re-process bookmarks with updated prompt (#37)

## v0.6.2 (2026-05-17)

### Fix

- derive note title from first H1 heading instead of filename slug (#35)

## v0.6.1 (2026-05-16)

### Fix

- quote {{date}} in note template to prevent YAML parsing as mapping (#34)

## v0.6.0 (2026-05-16)

### Feat

- add dockerfile-roast, actionlint, govulncheck, yamllint, and rumdl linters (#32)

## v0.5.2 (2026-05-16)

### Refactor

- harden codebase with context propagation, security, and tests (#31)

## v0.5.1 (2026-05-16)

### Refactor

- simplify to Docker-only distribution (#28)

## v0.5.0 (2026-05-16)

### Feat

- add package:binary:all task for compressed release archives (#27)

## v0.4.2 (2026-05-16)

### Refactor

- separate workflows into CI, Bump, and Release (#26)

## v0.4.1 (2026-05-16)

### Fix

- use mise for Go builds in bump workflow (#25)

## v0.4.0 (2026-05-16)

### Feat

- reuse CI build artifacts instead of rebuilding on release (#24)

## v0.3.0 (2026-05-16)

### Feat

- attach cross-compiled binaries to GitHub releases & fix Docker image tags (#23)

## v0.2.0 (2026-05-16)

### Feat

- add release workflow and parallelize CI jobs (#22)

## v0.1.1 (2026-05-16)

### Fix

- read CIBOTBM_APP_ID from secrets instead of vars (#21)

## v0.1.0 (2026-05-16)

### Feat

- add personal notes indexing to knowledge graph (#18)
- add Commitizen for automatic versioning and changelog generation (#14)
- auto-reconcile deleted or empty vault wiki files (#13)
- add YouTube transcript support via Supadata API (#12)
- expand wiki page enrichment with richer content and guardrails
- add URL fetch as last-resort retrieval strategy
- upsert LucidVault retrieval strategy into host CLAUDE.md at startup

### Fix

- use GitHub App token to push bump commits to protected main (#20)
- update bump workflow for Commitizen v4 (#17)
- exclude commitizen from Docker image build (#16)
- exclude commitizen from Docker image build (#15)
- remove lastSyncAt filter from FetchBookmarks to fetch all bookmarks (#8)
- prevent sync state from advancing past failed bookmarks (#2)
- fetch bookmarks oldest-first and advance sync state correctly
- increase Ollama API timeouts to prevent header timeout on large prompts
- use mise-based builder in Dockerfile for consistent toolchain
- binary rename to lucidvault for mise run build:binary task

### Refactor

- use /src as Docker builder WORKDIR instead of /app
