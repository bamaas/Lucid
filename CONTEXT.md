# LucidVault — Ubiquitous Language

Domain glossary for LucidVault. Pure terminology — no implementation details.

## Core Concepts

**Vault**: An Obsidian-compatible directory of markdown files that forms the user's personal knowledge base. Contains wiki pages, raw pages, notes, and an index.

**Inbox**: The single entry point for all URLs entering the system. A directory of markdown files (`inbox/*.md`), each representing one URL to process. All sources (manual or automated) create inbox files — nothing bypasses the inbox.

**Feeder**: An optional external source that creates inbox files automatically. Raindrop.io is currently the only feeder. Feeders do not process URLs — they only populate the inbox.

## Content Types

**Raw Page**: The full scraped content of a URL, stored as markdown in the vault. Unprocessed — preserves the original source material.

**Wiki Page**: An LLM-enriched summary of a raw page or note, stored as markdown in the vault. Contains tags, key takeaways, and wiki-links. The primary reading format.

**Note**: A user-authored markdown file in the vault (not scraped from a URL). Notes can be auto-tagged and get a wiki page copy with tags.

**Inbox Item**: A markdown file in the inbox directory representing a URL to process. May contain optional YAML frontmatter (title, tags). Deleted after successful processing. After a **Failed Scrape** it stays in the inbox and records the number of attempts and the last error in its frontmatter; after 5 failed attempts it is parked in `inbox/failed/`, which is never processed until the user moves it back.

**Failed Scrape**: A scrape that returns an error, a non-success status, or content that is not the page itself (a block or bot-check page, near-empty text, or script code). It produces no Raw Page or Wiki Page and does not mark the URL processed.

## Processing

**Enrichment**: The process of sending scraped content to an LLM and receiving a wiki-formatted summary with tags, key takeaways, and wiki-links.

**Enrichment Backend**: The LLM that Enrichment and Tag Suggestion send their prompts to. Any endpoint that speaks the OpenAI-compatible chat API — Ollama Cloud, a self-hosted Ollama, or a wrapper around another LLM tool. Swapping the backend never changes what a Wiki Page looks like.

**Scraping**: Fetching the readable content of a URL. YouTube videos use Supadata transcripts. Web pages go through the **Scrape Chain**.

**Scrape Chain**: The ordered list of sources tried for a web page until one returns real content: the repository README for a GitHub repository, then Jina Reader, then the page itself fetched directly, then the latest Wayback Machine snapshot, then — only when the user has configured it — Tavily's paid extraction. Content that fails the check for a **Failed Scrape** moves on to the next source. When every source fails, the scrape is a **Failed Scrape**.

**Scrape Source**: The step of the Scrape Chain (or Supadata) that produced a page's content.

**Tag Suggestion**: The process of sending a note's content to an LLM to generate relevant tags. Applied to notes that lack tags.

## Organization

**Index**: A single markdown file (`index.md`) in the vault root that catalogs all processed pages. Append-only, idempotent by slug.

**Slug**: A URL-safe, filesystem-safe identifier derived from a page title. Used as the filename for raw and wiki pages.

**Wiki Slug (Note)**: A note's slug, assigned once and remembered for that note rather than recomputed from the filename on every cycle. Starts as the note's basename; if that's already claimed by another page, the first free `<slug>-2`, `<slug>-3`, ... is claimed instead. Stable after the first write: editing the note keeps its page; only moving or renaming it can reassign a slug.

## State

**Bookmark**: A record in the SQLite database representing a processed URL. Used for deduplication — if a URL's bookmark exists, it won't be reprocessed.

**Content Hash**: A hash of a note's content stored in the database. Used to detect changes — only notes with changed content are re-enriched.

## Retrieval

**Agent Web Search**: Web search performed by the AI agent using its *own* configured search capability. LucidVault does not perform, proxy, or provide web search — it only instructs the agent how to use whatever search tool the agent already has.

**Web Search Strategy**: The vault's instruction to the agent (carried in AGENTS.md) on whether and when to use Agent Web Search relative to the vault, and how to rank and attribute results. The curated vault is weighted above web results by default, though recency can override for time-sensitive questions. Configurable, and can be turned off entirely.

## Infrastructure

**LiveSync**: Obsidian LiveSync, a community plugin that synchronizes vaults across devices via CouchDB replication. Handled entirely at the infrastructure layer — zero application code changes.

**LiveSync Bridge**: A sidecar service that bidirectionally syncs between CouchDB (LiveSync format) and a local filesystem. Shares a persistent volume with LucidVault.
