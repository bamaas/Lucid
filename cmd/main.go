package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"lucidvault/internal/agentsmd"
	"lucidvault/internal/claudemd"
	"lucidvault/internal/enrich"
	"lucidvault/internal/inbox"
	"lucidvault/internal/mcpserver"
	"lucidvault/internal/notes"
	"lucidvault/internal/raindrop"
	"lucidvault/internal/scraper"
	"lucidvault/internal/store"
	"lucidvault/internal/vault"
)

type config struct {
	raindropToken     string
	enrichAPIKey      string
	enrichModel       string
	vaultPath         string
	pollInterval      time.Duration
	enrichDelayMs     int
	enrichRetries     int
	supadataAPIKey    string
	supadataLang      string
	jinaAPIKey        string
	tavilyAPIKey      string
	enrichBaseURL     string
	forceReEnrich     bool
	forceReFetch      bool
	hygieneInterval   int
	mcpHTTPAddr       string
	mcpAllowedHosts   []string
	mcpReadTools      bool
	webSearchStrategy agentsmd.WebSearchStrategy
	claudeMDVaultPath string
}

// pollCycleCount tracks the number of poll cycles for hygiene scheduling.
// TODO: move to struct field when poll loop is refactored into a type.
var pollCycleCount int

func main() {
	// Handle "mcp" subcommand before flag parsing.
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		runMCP(os.Args[2:])
		return
	}

	reEnrich := flag.Bool("re-enrich", false, "re-enrich all bookmarks using updated prompt, then exit")
	reFetch := flag.Bool("re-fetch", false, "re-fetch all bookmarks from external sources to inbox, then exit")
	rebuildEdges := flag.Bool("rebuild-edges", false, "force full rebuild of wikilink edges, then continue normally")
	flag.Parse()

	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	if *reEnrich && *reFetch {
		slog.Error("--re-enrich and --re-fetch are mutually exclusive")
		os.Exit(1)
	}

	cfg, err := loadConfig(*reEnrich, *reFetch)
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	if cfg.forceReFetch && cfg.raindropToken == "" {
		slog.Error("--re-fetch requires an external source (set RAINDROP_ACCESS_TOKEN)")
		os.Exit(1)
	}

	// Upsert LucidVault section into host CLAUDE.md (best-effort)
	claudeMDPath := os.Getenv("CLAUDE_MD_PATH")
	if claudeMDPath == "" {
		claudeMDPath = "/CLAUDE.md"
	}
	claudeMDVaultPath, usingVaultPathFallback := resolveClaudeMDVaultPath(cfg)
	upsertClaudeMD(claudeMDPath, claudeMDVaultPath, usingVaultPathFallback, slog.Default())

	// Resolve the actual path inside the container (may differ from VAULT_PATH on Docker Desktop/macOS)
	vaultPath := resolveContainerPath(cfg.vaultPath)
	if vaultPath != cfg.vaultPath {
		slog.Info("resolved vault mount point", "host_path", cfg.vaultPath, "container_path", vaultPath)
	}

	// Initialize vault
	v := vault.New(vaultPath)
	if err := v.Init(); err != nil {
		slog.Error("failed to initialize vault", "error", err)
		os.Exit(1)
	}
	slog.Info("vault initialized", "path", vaultPath)

	// Initialize SQLite store
	dbPath := filepath.Join(vaultPath, ".lucidvault.db")
	db, err := store.New(dbPath)
	if err != nil {
		slog.Error("failed to initialize database", "error", err)
		os.Exit(1)
	}
	defer func() { _ = db.Close() }()
	slog.Info("database initialized", "path", dbPath)

	// Edge rebuild: trigger on --rebuild-edges flag or when edges table is empty (D5)
	rebuildNeeded := *rebuildEdges
	if !rebuildNeeded {
		edgeCount, err := db.EdgeCount()
		if err != nil {
			slog.Error("failed to check edge count", "error", err)
		} else if edgeCount == 0 {
			rebuildNeeded = true
			slog.Info("edges table empty, triggering full rebuild")
		}
	}
	if rebuildNeeded {
		if err := rebuildAllEdges(db, v); err != nil {
			slog.Error("failed to rebuild edges", "error", err)
		}
	}

	// Initialize Raindrop client (optional)
	var rd *raindrop.Client
	if cfg.raindropToken != "" {
		rd = raindrop.NewClient(cfg.raindropToken)
		slog.Info("raindrop source enabled")
	}

	// Initialize scraper and enricher
	sc := newScraper(cfg)
	en := enrich.NewClient(cfg.enrichAPIKey, cfg.enrichModel, cfg.enrichRetries, cfg.enrichDelayMs)
	en.SetBaseURL(cfg.enrichBaseURL)

	// Graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigChan
		slog.Info("shutdown signal received, finishing current item...", "signal", sig)
		cancel()
	}()

	// Serve MCP over HTTP in-process, sharing the pipeline's store and vault.
	// Skipped for one-shot modes (--re-enrich / --re-fetch) which exit quickly.
	if cfg.mcpHTTPAddr != "" && !cfg.forceReEnrich && !cfg.forceReFetch {
		mcpSrv := mcpserver.NewServer(v, db, cfg.mcpReadTools)
		slog.Info("starting in-process MCP HTTP server",
			"addr", cfg.mcpHTTPAddr,
			"allowed_hosts", cfg.mcpAllowedHosts,
		)
		go func() {
			if err := mcpserver.ServeHTTP(ctx, mcpSrv, cfg.mcpHTTPAddr, cfg.mcpAllowedHosts); err != nil {
				slog.Error("mcp http server failed", "error", err)
				cancel() // a bind failure must not leave a half-running daemon
			}
		}()
	}

	slog.Info("starting lucidvault",
		"poll_interval", cfg.pollInterval,
		"enrich_base_url", en.BaseURL(),
		"model", cfg.enrichModel,
		"raindrop_enabled", rd != nil,
		"force_re_enrich", cfg.forceReEnrich,
		"force_re_fetch", cfg.forceReFetch,
	)

	// Run immediately on startup, then on ticker
	runPollCycle(ctx, cfg, rd, sc, en, db, v)

	if cfg.forceReEnrich {
		slog.Info("re-enrichment complete, exiting")
		return
	}

	if cfg.forceReFetch {
		slog.Info("re-fetch complete, exiting")
		return
	}

	ticker := time.NewTicker(cfg.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			slog.Info("shutting down")
			return
		case <-ticker.C:
			runPollCycle(ctx, cfg, rd, sc, en, db, v)
		}
	}
}

// newScraper builds the Scraper used by the pipeline: wires the optional
// Jina Reader API key (SetJinaAPIKey — never logging the key itself), the
// optional Tavily Extract last-resort step (SetTavilyAPIKey — ADR-034) and,
// when configured, the Supadata YouTube transcript client.
func newScraper(cfg *config) *scraper.Scraper {
	sc := scraper.New()
	sc.SetJinaAPIKey(cfg.jinaAPIKey)
	if cfg.jinaAPIKey != "" {
		slog.Info("jina api key configured")
	}
	sc.SetTavilyAPIKey(cfg.tavilyAPIKey)
	if cfg.tavilyAPIKey != "" {
		slog.Info("tavily extract enabled as last scrape step")
	}
	if cfg.supadataAPIKey != "" {
		yt := scraper.NewYouTubeClient(cfg.supadataAPIKey)
		yt.SetLang(cfg.supadataLang)
		sc.SetYouTubeClient(yt)
		slog.Info("youtube transcript support enabled via supadata", "lang", cfg.supadataLang)
	}
	return sc
}

func runPollCycle(ctx context.Context, cfg *config, rd *raindrop.Client, sc *scraper.Scraper, en *enrich.Client, db *store.Store, v *vault.Vault) {
	if ctx.Err() != nil {
		return
	}

	// Step 1: Sync Raindrop bookmarks to inbox (optional)
	if rd != nil {
		syncRaindropToInbox(ctx, rd, db, v, cfg.forceReFetch)
	}

	// Step 2: Process inbox
	backendUnavailable := false
	if cfg.forceReEnrich {
		backendUnavailable = reEnrichAll(ctx, en, db, v)
	} else {
		backendUnavailable = processInbox(ctx, sc, en, db, v)
	}

	// Step 3: Process notes. Skipped when either Step 2 path (reEnrichAll or
	// the normal processInbox) just stopped early because the Enrichment
	// Backend is unavailable — calling it again from the same poll cycle
	// would only repeat the same failure.
	if !backendUnavailable {
		processNotes(ctx, en, db, v)
	}

	// Step 4: Hygiene cycle (every Nth poll cycle)
	pollCycleCount++
	if cfg.hygieneInterval > 0 && pollCycleCount%cfg.hygieneInterval == 0 {
		runHygiene(db, v)
	}

	// Step 5: Generate AGENTS.md
	generateAgentsMD(db, v, cfg.mcpReadTools, cfg.webSearchStrategy)
}

func syncRaindropToInbox(ctx context.Context, rd *raindrop.Client, db *store.Store, v *vault.Vault, force bool) {
	if ctx.Err() != nil {
		return
	}

	slog.Info("syncing raindrop bookmarks to inbox")

	bookmarks, err := rd.FetchBookmarks(ctx)
	if err != nil {
		slog.Error("failed to fetch raindrop bookmarks", "error", err)
		return
	}

	created, err := raindrop.SyncToInbox(bookmarks, db, v.BasePath, force)
	if err != nil {
		slog.Error("failed to sync bookmarks to inbox", "error", err)
		return
	}

	slog.Info("raindrop sync complete", "fetched", len(bookmarks), "new_inbox_files", created)
}

// processInbox processes every waiting inbox item. It returns true when the
// run stopped early because the Enrichment Backend became unavailable, so
// the caller (runPollCycle) can skip the rest of that poll cycle instead of
// calling the same dead backend again via processNotes.
func processInbox(ctx context.Context, sc *scraper.Scraper, en *enrich.Client, db *store.Store, v *vault.Vault) bool {
	if ctx.Err() != nil {
		return false
	}

	slog.Info("processing inbox")

	var processed, failed int
	seenPaths := make(map[string]bool)
	stoppedEarly := false
	backendUnavailable := false

	for {
		if ctx.Err() != nil {
			slog.Info("shutdown requested, stopping processing")
			stoppedEarly = true
			break
		}

		item, err := inbox.ScanNext(v.BasePath, seenPaths)
		if err != nil {
			slog.Error("failed to scan inbox", "error", err)
			stoppedEarly = true
			break
		}

		if item == nil {
			break
		}

		// Mark as seen for the rest of this cycle unconditionally, before
		// processing: every branch below (success, Delete failure, scrape
		// failure, any other error) must handle this item at most once per
		// cycle, not only the error branches.
		seenPaths[item.Path] = true

		if err := processInboxItem(ctx, *item, sc, en, db, v); err != nil {
			if errors.Is(err, enrich.ErrBackendUnavailable) {
				slog.Error("enrichment backend unavailable, stopping inbox cycle",
					"endpoint", en.BaseURL(), "error", err)
				stoppedEarly = true
				backendUnavailable = true
				break
			}

			if ctx.Err() != nil {
				slog.Info("shutdown requested, stopping processing")
				stoppedEarly = true
				break
			}

			if errors.Is(err, scraper.ErrScrapeFailed) {
				attempts, recErr := inbox.RecordFailure(item.Path, err.Error())
				switch {
				case recErr != nil:
					slog.Error("failed to record scrape failure", "path", item.Path, "error", recErr)
				case attempts >= inbox.MaxAttempts:
					newPath, moveErr := inbox.MoveToFailed(item.Path)
					if moveErr != nil {
						slog.Error("failed to move inbox item to inbox/failed", "path", item.Path, "error", moveErr)
					} else {
						slog.Warn("scrape failed too often, moved to inbox/failed",
							"url", item.URL, "attempts", attempts, "path", newPath, "error", err)
					}
				default:
					slog.Warn("scrape failed, will retry next cycle",
						"url", item.URL, "attempts", attempts, "max", inbox.MaxAttempts, "error", err)
				}
				failed++
				continue
			}

			slog.Error("failed to process inbox item", "url", item.URL, "error", err)
			failed++
			continue
		}

		// Delete inbox file after successful processing. A failure here (e.g.
		// EACCES on a read-only inbox dir) must not retry or count against
		// failed — the bookmark was already processed successfully; only the
		// stale inbox file lingers, and seenPaths above already keeps it from
		// being re-scanned this cycle.
		if err := inbox.Delete(item.Path); err != nil {
			slog.Error("failed to delete inbox file", "path", item.Path, "error", err)
		}

		processed++
	}

	// The inbox is only "empty, nothing to process" when the scan genuinely
	// found zero items. Stopping early (shutdown, scan error, or a backend
	// that just became unavailable) can also leave processed == 0 && failed
	// == 0 while unprocessed items remain, which must not be logged as if
	// the inbox were empty.
	if processed == 0 && failed == 0 && !stoppedEarly {
		slog.Info("inbox empty, nothing to process")
		return backendUnavailable
	}

	if failed > 0 {
		slog.Warn("some inbox items failed — will be retried next cycle", "failed", failed)
	}

	slog.Info("inbox cycle complete", "processed", processed, "failed", failed)
	return backendUnavailable
}

// processInboxItem scrapes and enriches one inbox item and writes its raw
// and wiki pages. Before writing the wiki page it carries over any
// auto-linked ## Related lines already on that slug's existing page, but
// only when that page belongs to this same bookmark URL (e.g. the same URL
// dropped into the inbox again; ADR-014), so re-processing never drops
// backlinks other pages already added (ADR-018, ADR-020). A slug collision
// between two different, unrelated URLs is issue #102 (needs-decision) and
// is intentionally left to overwrite the page as before.
func processInboxItem(ctx context.Context, item inbox.Item, sc *scraper.Scraper, en *enrich.Client, db *store.Store, v *vault.Vault) error {
	slug := vault.GenerateSlug(item.Title)
	rawFilename := vault.GenerateRawFilename(slug)
	dateSaved := time.Now().Format("2006-01-02")

	slog.Info("processing inbox item", "title", item.Title, "url", item.URL)

	// Scrape via Jina (or YouTube via Supadata)
	scrapeResult, err := sc.Scrape(ctx, item.URL)
	if err != nil || scrapeResult == nil || !scrapeResult.OK {
		if err == nil {
			err = fmt.Errorf("%w: scraper returned no content for %s", scraper.ErrScrapeFailed, item.URL)
		}
		return fmt.Errorf("scraping %s: %w", item.URL, err)
	}
	rawContent := scrapeResult.Content

	// Write raw file
	rawFormatted := vault.FormatRawContent(item.Title, item.URL, dateSaved, item.Tags, rawContent)
	rawPath, err := v.WriteRaw(rawFilename, rawFormatted)
	if err != nil {
		return fmt.Errorf("writing raw file: %w", err)
	}

	// Read index and soul for enrichment context
	index, err := v.ReadIndex()
	if err != nil {
		slog.Warn("failed to read index.md", "error", err)
	}
	profile, err := v.ReadSoul()
	if err != nil {
		slog.Warn("failed to read soul.md", "error", err)
	}

	// Enrich via Ollama
	enrichInput := &enrich.EnrichInput{
		Content:     rawContent,
		Index:       index,
		UserTags:    item.Tags,
		RawFilename: rawFilename,
		Title:       item.Title,
		URL:         item.URL,
		DateSaved:   dateSaved,
		Profile:     profile,
	}

	wikiContent, err := en.Enrich(ctx, enrichInput)
	if err != nil {
		return fmt.Errorf("enriching: %w", err)
	}
	wikiContent = vault.FixFrontmatter(wikiContent)

	// Carry over any auto-linked ## Related lines already on this slug's
	// wiki page, but only when that page belongs to this same bookmark URL
	// (e.g. the same URL dropped into the inbox again; ADR-014). A slug
	// collision between two different URLs (#102) must keep overwriting the
	// page, matching pre-#96 behavior.
	wikiFilename := slug + ".md"
	wikiRelPath := filepath.Join("wiki", wikiFilename)
	normalizedURL := vault.NormalizeURL(item.URL)
	existing, err := db.GetBookmarkByURL(normalizedURL)
	if err != nil {
		return fmt.Errorf("looking up existing bookmark for %s: %w", item.URL, err)
	}
	sameURLReprocess := existing != nil && existing.WikiPath == wikiRelPath

	// The carry-over read and the wiki write run inside the file lock so a
	// concurrent MCP writer to the same page (ADR-019) can't interleave
	// between them, mirroring reEnrichBookmark.
	finalContent := wikiContent
	var wikiPath string
	err = db.WithFileLock(func() error {
		if sameURLReprocess {
			carried, carryErr := carryOverRelatedLines(v, wikiRelPath, wikiContent)
			if carryErr != nil {
				return carryErr
			}
			finalContent = carried
		}

		p, writeErr := v.WriteWiki(wikiFilename, finalContent)
		if writeErr != nil {
			return fmt.Errorf("writing wiki file: %w", writeErr)
		}
		wikiPath = p
		return nil
	})
	if err != nil {
		return err
	}

	// Sync wikilink edges incrementally
	syncEdgesFromContent(db, slug, finalContent)

	// Extract tags from enriched content for index
	tags := notes.ParseFrontmatter(finalContent)
	if len(tags) == 0 {
		tags = item.Tags
	}

	// Remove old index entry (for reprocessing case) and add new one
	if err := v.RemoveFromIndex(slug); err != nil {
		slog.Warn("failed to remove old index entry", "slug", slug, "error", err)
	}

	title := item.Title
	if enrichedTitle := notes.ParseTitle(finalContent); enrichedTitle != "" {
		title = enrichedTitle
	}
	if err := v.UpdateIndex(slug, title, tags); err != nil {
		return fmt.Errorf("updating index: %w", err)
	}

	// Auto-link: add backlinks to related pages
	autoLinkRelated(db, v, slug, tags, finalContent)

	// Upsert to database
	record := &store.BookmarkRecord{
		WikiPath:      wikiPath,
		RawPath:       rawPath,
		Title:         item.Title,
		URL:           item.URL,
		URLNormalized: normalizedURL,
		ProcessedAt:   time.Now(),
	}
	if err := db.UpsertBookmark(record); err != nil {
		return fmt.Errorf("upserting bookmark record: %w", err)
	}

	slog.Info("inbox item processed", "title", item.Title, "wiki", wikiPath, "raw", rawPath)
	return nil
}

// reEnrichAll re-enriches every stored bookmark. It returns true when the
// run stopped early because the Enrichment Backend became unavailable, so
// the caller (runPollCycle) can skip the rest of that poll cycle instead of
// calling the same dead backend again via processNotes.
func reEnrichAll(ctx context.Context, en *enrich.Client, db *store.Store, v *vault.Vault) bool {
	if ctx.Err() != nil {
		return false
	}

	slog.Info("re-enriching all bookmarks")

	records, err := db.ListBookmarks()
	if err != nil {
		slog.Error("failed to list bookmarks for re-enrichment", "error", err)
		return false
	}

	var processed, failed int
	backendUnavailable := false

	for _, rec := range records {
		if ctx.Err() != nil {
			slog.Info("shutdown requested, stopping re-enrichment")
			break
		}

		if err := reEnrichBookmark(ctx, rec, en, db, v); err != nil {
			if errors.Is(err, enrich.ErrBackendUnavailable) {
				slog.Error("enrichment backend unavailable, stopping re-enrichment",
					"endpoint", en.BaseURL(), "error", err)
				backendUnavailable = true
				break
			}
			slog.Error("failed to re-enrich bookmark", "title", rec.Title, "error", err)
			failed++
			continue
		}
		processed++
	}

	slog.Info("re-enrichment complete", "processed", processed, "failed", failed)
	return backendUnavailable
}

// reEnrichBookmark re-runs enrichment on a bookmark's stored raw content and
// rewrites its wiki page. The old page's auto-linked ## Related lines are
// carried over, its outbound edges are re-synced to the new content (with
// the old slug's edges cleared on a slug change), and auto-linking re-runs
// with the new tags — mirroring processNotes (ADR-018, ADR-020; see #96).
func reEnrichBookmark(ctx context.Context, rec store.BookmarkRecord, en *enrich.Client, db *store.Store, v *vault.Vault) error {
	slog.Info("re-enriching bookmark", "title", rec.Title, "url", rec.URL)

	if rec.RawPath == "" {
		return fmt.Errorf("no raw path for bookmark %q, cannot re-enrich", rec.Title)
	}
	if rec.WikiPath == "" {
		return fmt.Errorf("no wiki path for bookmark %q, cannot re-enrich", rec.Title)
	}

	rawContent, err := v.ReadFile(rec.RawPath)
	if err != nil {
		return fmt.Errorf("reading raw file for re-enrichment: %w", err)
	}

	index, err := v.ReadIndex()
	if err != nil {
		slog.Warn("failed to read index.md", "error", err)
	}
	profile, err := v.ReadSoul()
	if err != nil {
		slog.Warn("failed to read soul.md", "error", err)
	}

	slug := vault.GenerateSlug(rec.Title)
	dateSaved := rec.ProcessedAt.Format("2006-01-02")

	// Recover user tags from the raw file frontmatter for enrichment context
	userTags := notes.ParseFrontmatter(rawContent)

	enrichInput := &enrich.EnrichInput{
		Content:     rawContent,
		Index:       index,
		UserTags:    userTags,
		RawFilename: filepath.Base(rec.RawPath),
		Title:       rec.Title,
		URL:         rec.URL,
		DateSaved:   dateSaved,
		Profile:     profile,
	}

	wikiContent, err := en.Enrich(ctx, enrichInput)
	if err != nil {
		return fmt.Errorf("re-enriching: %w", err)
	}
	wikiContent = vault.FixFrontmatter(wikiContent)

	// Handle slug change: remove old index entry, carry over this page's
	// existing auto-linked ## Related lines, and write the new wiki file —
	// all inside the file lock, so a concurrent MCP writer (ADR-019) can't
	// mutate the same page between the carry-over read and the write
	// (mirrors processNotes; see docs/adr/018, docs/adr/020).
	wikiFilename := slug + ".md"
	oldSlug := strings.TrimSuffix(filepath.Base(rec.WikiPath), ".md")
	var wikiPath string
	final := wikiContent
	err = db.WithFileLock(func() error {
		carried, carryErr := carryOverRelatedLines(v, rec.WikiPath, wikiContent)
		if carryErr != nil {
			return carryErr
		}
		final = carried

		if oldSlug != slug {
			if err := v.RemoveFromIndex(oldSlug); err != nil {
				return fmt.Errorf("removing old index entry: %w", err)
			}
			if err := v.DeleteFile(rec.WikiPath); err != nil {
				slog.Warn("failed to delete old wiki file", "path", rec.WikiPath, "error", err)
			}
		} else {
			if err := v.RemoveFromIndex(slug); err != nil {
				return fmt.Errorf("removing old index entry: %w", err)
			}
		}

		p, writeErr := v.WriteWiki(wikiFilename, final)
		if writeErr != nil {
			return fmt.Errorf("writing wiki file: %w", writeErr)
		}
		wikiPath = p
		return nil
	})
	if err != nil {
		return err
	}

	// Sync wikilink edges incrementally from the merged content
	syncEdgesFromContent(db, slug, final)
	if oldSlug != slug {
		// The old slug no longer has a wiki page; clear its stale outbound
		// edges. Inbound edges to oldSlug are left alone (out of scope, #96).
		if err := db.UpsertEdgesFrom(oldSlug, "wikilink", nil); err != nil {
			slog.Warn("failed to clear stale outbound edges", "slug", oldSlug, "error", err)
		}
	}

	// Update index entry
	tags := notes.ParseFrontmatter(final)
	title := rec.Title
	if enrichedTitle := notes.ParseTitle(final); enrichedTitle != "" {
		title = enrichedTitle
	}
	if err := v.UpdateIndex(slug, title, tags); err != nil {
		return fmt.Errorf("updating index: %w", err)
	}

	// Auto-link: add backlinks to related pages
	autoLinkRelated(db, v, slug, tags, final)

	// Update the DB record
	rec.WikiPath = wikiPath
	rec.ProcessedAt = time.Now()
	if err := db.UpsertBookmark(&rec); err != nil {
		return fmt.Errorf("updating bookmark record: %w", err)
	}

	slog.Info("bookmark re-enriched", "title", rec.Title, "wiki", wikiPath)
	return nil
}

func processNotes(ctx context.Context, en *enrich.Client, db *store.Store, v *vault.Vault) {
	if ctx.Err() != nil {
		return
	}

	slog.Info("scanning notes")

	if repaired, err := db.RepairDuplicateNoteWikiPaths(); err != nil {
		slog.Error("failed to repair duplicate note wiki paths", "error", err)
	} else if repaired > 0 {
		slog.Info("repaired duplicate note wiki paths", "count", repaired)
	}

	scanned, err := notes.Scan(v.BasePath)
	if err != nil {
		slog.Error("failed to scan notes", "error", err)
		return
	}

	// Build full set of scanned paths upfront for deletion detection.
	// This must happen before the processing loop so that an early shutdown
	// doesn't cause the reconciliation step to falsely delete valid notes.
	scannedPaths := make(map[string]struct{}, len(scanned))
	for _, nf := range scanned {
		scannedPaths[nf.Path] = struct{}{}
	}

	// Reconcile deletions BEFORE processing new/changed notes. A note moved
	// from one folder to another (e.g. notes/a/foo.md -> notes/b/foo.md)
	// has no DB record at its new path, so resolveNoteWikiSlug below would
	// treat it as brand new and suffix it (rule 2) unless the old path's
	// wiki page is freed first. Running the reconcile first frees that slug
	// so the moved note reclaims its bare "foo" slug instead of permanently
	// shifting to "foo-2" (see docs/adr/029-note-wiki-slug-claim-with-suffix.md).
	if ctx.Err() != nil {
		slog.Info("shutdown requested, skipping notes deletion reconcile")
	} else {
		dbNotes, err := db.ListNotes()
		if err != nil {
			slog.Error("failed to list notes from db", "error", err)
		} else {
			var deleted int
			for _, rec := range dbNotes {
				if _, exists := scannedPaths[rec.Path]; exists {
					continue
				}
				// Another note record may still claim this wiki_path (e.g. a
				// vault not yet reprocessed since the one-time duplicate
				// repair). In that case only drop this record — the page and
				// index entry belong to the surviving note.
				shared, err := db.NoteWikiPathShared(rec.Path, rec.WikiPath)
				if err != nil {
					slog.Error("failed to check shared wiki path for deleted note", "path", rec.Path, "error", err)
					continue
				}
				if !shared {
					// Remove index entry by the resolved slug, not the filename.
					wikiSlug := strings.TrimSuffix(filepath.Base(rec.WikiPath), ".md")
					if wikiSlug != "" {
						if err := v.RemoveFromIndex(wikiSlug); err != nil {
							slog.Error("failed to remove note from index", "path", rec.Path, "error", err)
							continue
						}
					}
					if rec.WikiPath != "" {
						if err := v.DeleteFile(rec.WikiPath); err != nil {
							slog.Error("failed to delete wiki copy for note", "path", rec.WikiPath, "error", err)
						}
					}
				}
				if err := db.DeleteNote(rec.Path); err != nil {
					slog.Error("failed to delete note record", "path", rec.Path, "error", err)
				} else {
					slog.Info("note removed", "path", rec.Path)
					deleted++
				}
			}
			if deleted > 0 {
				slog.Info("reconciled deleted notes", "count", deleted)
			}
		}
	}

	// Read index and soul for tag suggestion context
	index, err := v.ReadIndex()
	if err != nil {
		slog.Warn("failed to read index.md for notes", "error", err)
	}
	profile, err := v.ReadSoul()
	if err != nil {
		slog.Warn("failed to read soul.md for notes", "error", err)
	}

	var indexed, updated, skipped int

	for _, nf := range scanned {
		if ctx.Err() != nil {
			slog.Info("shutdown requested, stopping notes processing")
			break
		}

		rec, recExists, err := db.GetNote(nf.Path)
		if err != nil {
			slog.Error("failed to check note record", "path", nf.Path, "error", err)
			continue
		}
		existingHash := rec.ContentHash

		if existingHash == nf.ContentHash {
			skipped++
			continue
		}

		// Read note content for wiki copy
		// TODO: cache content in NoteFile to avoid double read (Scan already reads for hashing)
		absPath := filepath.Join(v.BasePath, nf.Path)
		data, err := os.ReadFile(absPath)
		if err != nil {
			slog.Error("failed to read note file", "path", nf.Path, "error", err)
			continue
		}
		content := string(data)

		// Determine tags: use existing tags or auto-generate via LLM
		tags := nf.Tags
		if len(tags) == 0 {
			slog.Info("auto-tagging note", "path", nf.Path)
			tags, err = en.SuggestTags(ctx, &enrich.TagInput{
				Content: content,
				Title:   nf.Title,
				Index:   index,
				Profile: profile,
			})
			if err != nil {
				if errors.Is(err, enrich.ErrBackendUnavailable) {
					slog.Error("enrichment backend unavailable, stopping notes cycle",
						"endpoint", en.BaseURL(), "error", err)
					break
				}
				slog.Error("failed to suggest tags for note", "path", nf.Path, "error", err)
				continue
			}
		}

		// Build wiki copy: frontmatter + original body (stripped of existing frontmatter)
		body := notes.StripFrontmatter(content)
		wikiContent := buildNoteWikiContent(nf.Title, tags, body)

		// Resolve the wiki slug, remove any old index entry, carry over
		// ## Related lines, and write the wiki copy — all inside the file
		// lock, so a concurrent MCP writer (ADR-019) can't claim the same
		// slug in between the existence check and the write (ADR-029).
		var wikiSlug, wikiPath string
		finalContent := wikiContent
		err = db.WithFileLock(func() error {
			slug, slugErr := resolveNoteWikiSlug(db, v, rec, recExists, nf, scannedPaths)
			if slugErr != nil {
				return slugErr
			}
			wikiSlug = slug
			wikiFilename := wikiSlug + ".md"
			wikiRelPath := filepath.Join("wiki", wikiFilename)

			// Unconditional: after RepairDuplicateNoteWikiPaths clears
			// content_hash for every record in a duplicate group,
			// existingHash == "" for all of them, including the one that
			// ends up keeping the bare slug — UpdateIndex below is a no-op
			// if an entry already exists, so without this the index could
			// keep the OTHER (wrong) note's title/tags indefinitely. Safe
			// because rule 1 only returns a slug this note already owns
			// unshared, and rule 2 only returns a slug whose file is
			// empty/missing, so no other live page can legitimately own
			// this index entry at this point.
			if err := v.RemoveFromIndex(wikiSlug); err != nil {
				return fmt.Errorf("removing old index entry: %w", err)
			}

			if existingHash != "" {
				content, carryErr := carryOverRelatedLines(v, wikiRelPath, wikiContent)
				if carryErr != nil {
					return carryErr
				}
				finalContent = content
			}

			p, writeErr := v.WriteWiki(wikiFilename, finalContent)
			if writeErr != nil {
				return fmt.Errorf("writing wiki copy: %w", writeErr)
			}
			wikiPath = p
			return nil
		})
		if err != nil {
			slog.Error("failed to write wiki copy for note", "path", nf.Path, "error", err)
			continue
		}

		// Persist the slug claim right away, before the edge-sync/auto-link/
		// index side effects below run. If one of those fails and the loop
		// continues, the wiki page written above would otherwise be an
		// orphan with no DB record — on the next cycle resolveNoteWikiSlug
		// would see wiki/<slug>.md already has content (its own prior write)
		// and permanently suffix the note onto <slug>-2 instead of letting
		// it reclaim <slug> (see docs/adr/029). Re-persisting existingHash
		// (never "" for an existing note reaching this point, since the skip
		// check above already returned when existingHash == nf.ContentHash)
		// rather than clearing it to "" keeps the record's content_hash at
		// its pre-cycle value: it still never matches nf.ContentHash, so the
		// note is still picked up for reprocessing next cycle, but a retry's
		// own existingHash != "" check (above) still carries the old wiki
		// copy's auto-linked ## Related lines forward instead of treating the
		// retry as a brand-new note. The UpsertNote at the end of this loop
		// overwrites it with the real new hash once every side effect below
		// has succeeded.
		//
		// This must run AFTER WithFileLock has returned, not inside its
		// callback: WithFileLock holds BEGIN EXCLUSIVE on a dedicated
		// connection obtained via db.Conn, separate from the pooled *sql.DB
		// connection UpsertNote's Exec would use. In WAL mode a second
		// connection's write while that transaction is still open fails
		// immediately with SQLITE_BUSY rather than queuing behind it
		// (verified empirically against modernc.org/sqlite) — writing from
		// inside the callback would make every note's early claim fail. By
		// the time WithFileLock returns successfully its COMMIT has already
		// run and the write lock is free, so writing here is safe.
		if err := db.UpsertNote(nf.Path, existingHash, wikiPath); err != nil {
			slog.Error("failed to persist early slug claim for note", "path", nf.Path, "error", err)
			continue
		}

		// Sync wikilink edges incrementally
		syncEdgesFromContent(db, wikiSlug, finalContent)

		// Auto-link: add backlinks to related pages
		autoLinkRelated(db, v, wikiSlug, tags, finalContent)

		// Index the wiki slug (not the notes/ path)
		if err := v.UpdateIndex(wikiSlug, nf.Title, tags); err != nil {
			slog.Error("failed to update index for note", "path", nf.Path, "error", err)
			continue
		}

		if err := db.UpsertNote(nf.Path, nf.ContentHash, wikiPath); err != nil {
			slog.Error("failed to upsert note record", "path", nf.Path, "error", err)
			continue
		}

		if existingHash == "" {
			slog.Info("note indexed", "path", nf.Path, "wiki", wikiPath)
			indexed++
		} else {
			slog.Info("note updated", "path", nf.Path, "wiki", wikiPath)
			updated++
		}
	}

	slog.Info("notes cycle complete", "indexed", indexed, "updated", updated, "skipped", skipped)
}

// resolveNoteWikiSlug implements the ADR-029 slug resolution rules:
//  1. Reuse the note's stored wiki_path slug if no other note record whose
//     own source file is still in scannedPaths shares it. A record left
//     over from a note that no longer exists on disk doesn't count as a
//     collision — it's cleaned up separately by the deletion reconcile.
//  2. Otherwise claim the first free "<base>", "<base>-2", ... "<base>-100"
//     slug, where "free" means both wiki/<candidate>.md has no content AND
//     no other note record already claims that wiki_path. The latter check
//     catches a hand-deleted wiki page whose owning note record hasn't been
//     reprocessed yet — without it, a new note could claim the same
//     wiki_path as that still-live record, creating a duplicate. Returns
//     an error if all 100 candidates are taken.
func resolveNoteWikiSlug(db *store.Store, v *vault.Vault, rec store.NoteRecord, recExists bool, nf notes.NoteFile, scannedPaths map[string]struct{}) (string, error) {
	if recExists && rec.WikiPath != "" {
		sharers, err := db.NotesSharingWikiPath(nf.Path, rec.WikiPath)
		if err != nil {
			return "", fmt.Errorf("checking shared wiki path for %q: %w", nf.Path, err)
		}
		shared := false
		for _, sharer := range sharers {
			if _, live := scannedPaths[sharer]; live {
				shared = true
				break
			}
		}
		if !shared {
			return strings.TrimSuffix(filepath.Base(rec.WikiPath), ".md"), nil
		}
	}

	base := notes.TitleFromFilename(nf.Path)
	for n := 1; n <= 100; n++ {
		candidate := base
		if n > 1 {
			candidate = fmt.Sprintf("%s-%d", base, n)
		}
		candidateWikiPath := "wiki/" + candidate + ".md"
		if v.FileHasContent(candidateWikiPath) {
			continue
		}
		// The file may be missing or empty (e.g. hand-deleted by the user)
		// while another note's DB record still claims this wiki_path. That
		// record is guaranteed to belong to a currently-scanned note: the
		// deletion reconcile at the top of processNotes already removed any
		// record whose own source file is no longer in scannedPaths before
		// this loop ever runs. Skip the candidate rather than create a
		// second record pointing at the same wiki_path.
		sharers, err := db.NotesSharingWikiPath(nf.Path, candidateWikiPath)
		if err != nil {
			return "", fmt.Errorf("checking shared wiki path for candidate %q: %w", candidateWikiPath, err)
		}
		if len(sharers) == 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no free wiki slug for %q: all suffixes 1-100 taken", nf.Path)
}

func buildNoteWikiContent(title string, tags []string, body string) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "title: %s\n", vault.QuoteYAMLValue(title))
	b.WriteString("tags:\n")
	for _, t := range tags {
		fmt.Fprintf(&b, "  - %s\n", t)
	}
	b.WriteString("type: note\n")
	b.WriteString("---\n\n")
	if body != "" {
		b.WriteString(body)
		b.WriteString("\n")
	}
	return b.String()
}

func loadConfig(forceReEnrich, forceReFetch bool) (*config, error) {
	raindropToken := os.Getenv("RAINDROP_ACCESS_TOKEN")

	vaultPath := os.Getenv("VAULT_PATH")
	if vaultPath == "" {
		return nil, fmt.Errorf("VAULT_PATH is required")
	}

	// ENRICH_BASE_URL / ENRICH_MODEL / ENRICH_API_KEY configure the
	// Enrichment Backend (ADR-031): any OpenAI-compatible chat completions
	// API. OLLAMA_BASE_URL / OLLAMA_MODEL / OLLAMA_API_KEY are deprecated
	// fallbacks, each logged once when used.
	enrichBaseURL, baseURLFromLegacy := resolveEnrichVar(
		os.Getenv("ENRICH_BASE_URL"), os.Getenv("OLLAMA_BASE_URL"), "ENRICH_BASE_URL", "OLLAMA_BASE_URL")
	if enrichBaseURL == "" {
		return nil, fmt.Errorf("ENRICH_BASE_URL is required: the base URL of an OpenAI-compatible API " +
			"(Ollama Cloud: https://ollama.com/v1, self-hosted Ollama: http://<host>:11434/v1)")
	}
	enrichBaseURL = strings.TrimRight(enrichBaseURL, "/")
	if baseURLFromLegacy && !strings.HasSuffix(enrichBaseURL, "/v1") {
		// OLLAMA_BASE_URL is an Ollama root, not an OpenAI-compatible base.
		enrichBaseURL += "/v1"
	}
	// A malformed value (e.g. a space in the host, or no scheme) would make
	// every request fail at http.NewRequestWithContext instead of
	// ErrBackendUnavailable, so it would retry and write stub pages for
	// every item — the exact outcome ADR-031 rejects. Catch it here instead,
	// at startup, and never echo the raw value: it may carry a password if
	// the user put one directly in the URL.
	if parsed, err := url.Parse(enrichBaseURL); err != nil || parsed.Host == "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("ENRICH_BASE_URL is not a valid http(s) URL")
	}

	enrichModel, _ := resolveEnrichVar(
		os.Getenv("ENRICH_MODEL"), os.Getenv("OLLAMA_MODEL"), "ENRICH_MODEL", "OLLAMA_MODEL")
	if enrichModel == "" {
		return nil, fmt.Errorf("ENRICH_MODEL is required")
	}

	enrichAPIKey, _ := resolveEnrichVar(
		os.Getenv("ENRICH_API_KEY"), os.Getenv("OLLAMA_API_KEY"), "ENRICH_API_KEY", "OLLAMA_API_KEY")

	pollInterval := 5 * time.Minute
	if v := os.Getenv("POLL_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("parsing POLL_INTERVAL: %w", err)
		}
		pollInterval = d
	}

	enrichDelayMs := 500
	if v := os.Getenv("ENRICH_DELAY_MS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return nil, fmt.Errorf("parsing ENRICH_DELAY_MS: %w", err)
		}
		enrichDelayMs = n
	}

	enrichRetries := 3
	if v := os.Getenv("ENRICH_MAX_RETRIES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return nil, fmt.Errorf("parsing ENRICH_MAX_RETRIES: %w", err)
		}
		enrichRetries = n
	}

	supadataAPIKey := os.Getenv("SUPADATA_API_KEY")

	// SUPADATA_LANG: preferred YouTube transcript language (ISO 639-1). Empty
	// keeps Supadata's default (first available track).
	supadataLang := strings.TrimSpace(os.Getenv("SUPADATA_LANG"))

	// JINA_API_KEY: optional Jina Reader API key, sent as "Authorization:
	// Bearer <key>" on requests to r.jina.ai. Raises the rate limit above the
	// keyless ~20 requests/minute. Whitespace-only counts as unset.
	jinaAPIKey := strings.TrimSpace(os.Getenv("JINA_API_KEY"))

	// TAVILY_API_KEY: optional Tavily Extract API key (ADR-034). When set,
	// Tavily Extract runs as the last step of the scrape chain, after
	// Wayback, only for URLs every free step failed on. Whitespace-only
	// counts as unset.
	tavilyAPIKey := strings.TrimSpace(os.Getenv("TAVILY_API_KEY"))

	hygieneInterval := 10
	if v := os.Getenv("HYGIENE_INTERVAL"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return nil, fmt.Errorf("parsing HYGIENE_INTERVAL: %w", err)
		}
		hygieneInterval = n
	}

	// MCP_HTTP_ADDR empty → in-process MCP server disabled (default).
	mcpHTTPAddr := os.Getenv("MCP_HTTP_ADDR")
	mcpAllowedHosts := parseAllowedHosts(os.LookupEnv("MCP_ALLOWED_HOST"))

	// MCP_READ_TOOLS off by default → the content-read MCP tools that duplicate
	// direct filesystem access are omitted, so filesystem-capable agents read
	// the vault natively. Enable for clients that reach the vault only over MCP.
	mcpReadTools := parseBoolEnv("MCP_READ_TOOLS")

	// AGENT_WEB_SEARCH_STRATEGY controls the AGENTS.md web-search guidance.
	// Unknown/empty falls back to the default; an unknown non-empty value warns.
	rawStrategy := os.Getenv("AGENT_WEB_SEARCH_STRATEGY")
	webSearchStrategy, ok := agentsmd.ParseWebSearchStrategy(rawStrategy)
	if !ok && rawStrategy != "" {
		slog.Warn("unknown AGENT_WEB_SEARCH_STRATEGY; falling back to default",
			"value", rawStrategy, "default", string(webSearchStrategy))
	}

	// CLAUDE_MD_VAULT_PATH describes the vault as the CLAUDE.md reader (the
	// host) sees it, per ADR-028 -- distinct from VAULT_PATH, which is the
	// pipeline's own (often container-local) view. A whitespace-only value is
	// treated as unset; surrounding whitespace on a real value is trimmed.
	claudeMDVaultPath := strings.TrimSpace(os.Getenv("CLAUDE_MD_VAULT_PATH"))

	return &config{
		raindropToken:     raindropToken,
		enrichAPIKey:      enrichAPIKey,
		enrichModel:       enrichModel,
		vaultPath:         vaultPath,
		pollInterval:      pollInterval,
		enrichDelayMs:     enrichDelayMs,
		enrichRetries:     enrichRetries,
		supadataAPIKey:    supadataAPIKey,
		supadataLang:      supadataLang,
		jinaAPIKey:        jinaAPIKey,
		tavilyAPIKey:      tavilyAPIKey,
		enrichBaseURL:     enrichBaseURL,
		forceReEnrich:     forceReEnrich,
		forceReFetch:      forceReFetch,
		hygieneInterval:   hygieneInterval,
		mcpHTTPAddr:       mcpHTTPAddr,
		mcpAllowedHosts:   mcpAllowedHosts,
		mcpReadTools:      mcpReadTools,
		webSearchStrategy: webSearchStrategy,
		claudeMDVaultPath: claudeMDVaultPath,
	}, nil
}

// resolveEnrichVar resolves one of the ENRICH_* settings against its
// deprecated OLLAMA_* fallback (ADR-031). Whitespace-only counts as unset for
// both. The new value wins whenever it is non-blank; otherwise the legacy
// value is used and a WARN is logged once, naming the replacement — never its
// value. usedLegacy reports which one was used, for callers that need to
// apply legacy-only normalization (e.g. appending "/v1").
func resolveEnrichVar(newValue, legacyValue, newName, legacyName string) (value string, usedLegacy bool) {
	if v := strings.TrimSpace(newValue); v != "" {
		return v, false
	}
	if v := strings.TrimSpace(legacyValue); v != "" {
		slog.Warn(legacyName + " is deprecated, use " + newName)
		return v, true
	}
	return "", false
}

// resolveClaudeMDVaultPath returns the vault path to advertise in the host
// CLAUDE.md pointer (ADR-028): CLAUDE_MD_VAULT_PATH when set, falling back to
// VAULT_PATH (the pipeline's own, possibly container-local, view). The second
// return value reports whether the fallback was used, so callers don't have
// to re-derive that condition themselves from cfg.
func resolveClaudeMDVaultPath(cfg *config) (path string, usingFallback bool) {
	if cfg.claudeMDVaultPath != "" {
		return cfg.claudeMDVaultPath, false
	}
	return cfg.vaultPath, true
}

// upsertClaudeMD writes the LucidVault pointer section into the host's
// CLAUDE.md, if the file exists at claudeMDPath (best-effort: a missing or
// unwritable CLAUDE.md must not fail pipeline startup). See
// logClaudeMDUpsertResult for the outcomes it logs.
func upsertClaudeMD(claudeMDPath, claudeMDVaultPath string, usingVaultPathFallback bool, logger *slog.Logger) {
	if _, err := os.Stat(claudeMDPath); err != nil {
		if !os.IsNotExist(err) {
			logger.Warn("cannot stat CLAUDE.md; skipping pointer upsert", "path", claudeMDPath, "error", err)
		}
		return
	}
	status, err := claudemd.Upsert(claudeMDPath, claudeMDVaultPath)
	logClaudeMDUpsertResult(status, err, claudeMDPath, claudeMDVaultPath, usingVaultPathFallback, logger)
}

// logClaudeMDUpsertResult logs the outcome of a claudemd.Upsert call.
//
// StatusSkippedDiverged does not also emit the vault-path-fallback warning:
// nothing was written in that case, so warning about the emitted path would
// be misleading. The default case has no currently-reachable Status value
// but stays as a guard against a future claudemd.Status variant being added
// without updating this switch.
func logClaudeMDUpsertResult(status claudemd.Status, err error, claudeMDPath, claudeMDVaultPath string, usingVaultPathFallback bool, logger *slog.Logger) {
	switch {
	case err != nil:
		logger.Warn("failed to upsert CLAUDE.md section", "path", claudeMDPath, "error", err)
	case status == claudemd.StatusSkippedDiverged:
		logger.Warn("CLAUDE.md section diverged from generated content; skipping",
			"path", claudeMDPath,
			"hint", "delete the lucidvault marker block in CLAUDE.md to let LucidVault regenerate it")
	case status == claudemd.StatusWrote:
		logger.Info("CLAUDE.md section upserted", "path", claudeMDPath)
		if usingVaultPathFallback {
			logger.Warn("CLAUDE_MD_VAULT_PATH is unset; CLAUDE.md advertises the pipeline's own VAULT_PATH, which may not resolve for the reader",
				"emitted_path", claudeMDVaultPath, "env", "CLAUDE_MD_VAULT_PATH")
		}
	default:
		logger.Warn("unexpected CLAUDE.md upsert status", "status", int(status), "path", claudeMDPath)
	}
}

// parseBoolEnv reads a boolean environment variable, returning false when the
// variable is unset, empty, or not parseable as a bool.
func parseBoolEnv(key string) bool {
	v, err := strconv.ParseBool(os.Getenv(key))
	return err == nil && v
}

// parseAllowedHosts resolves the MCP Host-guard allowlist from MCP_ALLOWED_HOST.
//   - unset (present=false)        → default localhost,127.0.0.1
//   - "*" or empty-after-trim      → nil (guard disabled; rely on network policy)
//   - comma-separated otherwise    → trimmed, non-empty entries
func parseAllowedHosts(value string, present bool) []string {
	if !present {
		return []string{"localhost", "127.0.0.1"}
	}
	if strings.TrimSpace(value) == "" || strings.TrimSpace(value) == "*" {
		return nil
	}
	var hosts []string
	for _, h := range strings.Split(value, ",") {
		h = strings.TrimSpace(h)
		if h != "" {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

// resolveContainerPath finds the actual mount point for a given host path by
// scanning /proc/self/mountinfo. On Docker Desktop for macOS, VAULT_PATH may
// be a host path like /Users/bas/git/.../test-vault while the volume is mounted
// at /vault — the mountinfo root field will be a suffix of the host path.
// Returns the host path unchanged if /proc/self/mountinfo is unavailable or no
// matching mount is found.
func resolveContainerPath(hostPath string) string {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return hostPath
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		// mountinfo: mountID parentID major:minor root mountPoint ...
		if len(fields) < 5 {
			continue
		}
		root, mountPoint := fields[3], fields[4]
		if root != "/" && strings.HasSuffix(hostPath, root) {
			return mountPoint
		}
	}
	return hostPath
}

// rebuildAllEdges performs a full scan of wiki/ and rebuilds all wikilink edges.
func rebuildAllEdges(db *store.Store, v *vault.Vault) error {
	slog.Info("rebuilding all wikilink edges")

	wikiFiles, err := v.ScanWikiDir()
	if err != nil {
		return fmt.Errorf("scanning wiki dir: %w", err)
	}

	var allEdges []store.Edge
	for _, relPath := range wikiFiles {
		content, err := v.ReadFile(relPath)
		if err != nil {
			slog.Warn("failed to read wiki file for edge rebuild", "path", relPath, "error", err)
			continue
		}
		slug := store.SlugFromWikiRelPath(relPath)
		links := mcpserver.ParseWikiLinks(content)
		for _, link := range links {
			allEdges = append(allEdges, store.Edge{
				FromSlug: slug,
				ToSlug:   link,
				Type:     "wikilink",
			})
		}
	}

	if err := db.RebuildEdges("wikilink", allEdges); err != nil {
		return fmt.Errorf("rebuilding edges: %w", err)
	}

	slog.Info("edge rebuild complete", "files_scanned", len(wikiFiles), "edges_created", len(allEdges))
	return nil
}

// syncEdgesFromContent parses wikilinks from content and upserts edges for the given slug.
func syncEdgesFromContent(db *store.Store, slug, content string) {
	links := mcpserver.ParseWikiLinks(content)
	var edges []store.Edge
	for _, link := range links {
		edges = append(edges, store.Edge{
			FromSlug: slug,
			ToSlug:   link,
			Type:     "wikilink",
		})
	}
	if err := db.UpsertEdgesFrom(slug, "wikilink", edges); err != nil {
		slog.Warn("failed to sync edges", "slug", slug, "error", err)
	}
}

// autoLinkRelated finds related pages by tag overlap and adds backlinks to them.
// It wraps file mutations in WithFileLock for cross-process safety.
func autoLinkRelated(db *store.Store, v *vault.Vault, slug string, tags []string, wikiContent string) {
	candidates, err := v.FindRelatedByTags(slug, tags)
	if err != nil {
		slog.Warn("failed to find related pages", "slug", slug, "error", err)
		return
	}

	for _, c := range candidates {
		line := c.BacklinkLine(slug)

		candidateWikiPath := filepath.Join("wiki", c.Slug+".md")
		err := db.WithFileLock(func() error {
			return v.UpdateRelatedSection(candidateWikiPath, []string{line})
		})
		if err != nil {
			slog.Warn("failed to update related section", "candidate", c.Slug, "error", err)
			continue
		}

		// Read updated candidate content and sync its edges
		updatedContent, err := v.ReadFile(candidateWikiPath)
		if err != nil {
			slog.Warn("failed to read updated candidate", "candidate", c.Slug, "error", err)
			continue
		}
		syncEdgesFromContent(db, c.Slug, updatedContent)

		slog.Info("auto-linked related page", "from", slug, "to", c.Slug, "shared_tags", c.SharedTags)
	}
}

// dropLinksToMissingPages drops carried-over links to deleted pages; otherwise
// each rebuild recreates an edge that hygiene's FindBrokenEdges then deletes.
func dropLinksToMissingPages(v *vault.Vault, links []string) []string {
	var kept []string
	for _, link := range links {
		slug := vault.ExtractSlugFromLink(link)
		if slug == "" || v.FileHasContent("wiki/"+slug+".md") {
			kept = append(kept, link)
		}
	}
	return kept
}

// carryOverRelatedLines reads the existing wiki page at wikiRelPath (if any)
// and returns newContent merged with its auto-linked ## Related lines, so a
// rewrite never drops backlinks other pages already added (ADR-018, ADR-020,
// same defect class as #96/#100). Returns newContent unchanged if there is no
// old page to read from.
func carryOverRelatedLines(v *vault.Vault, wikiRelPath, newContent string) (string, error) {
	oldContent, err := v.ReadFile(wikiRelPath)
	switch {
	case err == nil:
		carry := dropLinksToMissingPages(v, vault.AutoLinkedRelatedLines(oldContent))
		if len(carry) == 0 {
			return newContent, nil
		}
		return vault.MergeRelatedLinks(newContent, carry), nil
	case errors.Is(err, fs.ErrNotExist):
		return newContent, nil
	default:
		return "", fmt.Errorf("reading old wiki copy: %w", err)
	}
}

func runMCP(args []string) {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	httpAddr := fs.String("http", "", "Serve Streamable HTTP on this address (e.g. :8080). Default: stdio transport.")
	_ = fs.Parse(args)

	vaultPath := os.Getenv("VAULT_PATH")
	if vaultPath == "" {
		vaultPath = "/vault"
	}
	dbPath := filepath.Join(vaultPath, ".lucidvault.db")
	mcpserver.Run(vaultPath, *httpAddr, dbPath, parseBoolEnv("MCP_READ_TOOLS"))
}

// runHygiene orchestrates all hygiene steps.
func runHygiene(db *store.Store, v *vault.Vault) {
	slog.Info("running hygiene cycle")

	// 1. Broken edges: remove edges where target file doesn't exist
	broken, err := db.FindBrokenEdges(func(slug string) bool {
		return v.FileHasContent("wiki/" + slug + ".md")
	})
	if err != nil {
		slog.Error("hygiene: failed to find broken edges", "error", err)
	} else {
		for _, edge := range broken {
			if err := db.DeleteEdge(edge.FromSlug, edge.ToSlug); err != nil {
				slog.Error("hygiene: failed to delete broken edge", "from", edge.FromSlug, "to", edge.ToSlug, "error", err)
			} else {
				slog.Info("hygiene: deleted broken edge", "from", edge.FromSlug, "to", edge.ToSlug)
			}
		}
	}

	// 2. Bidirectional index sync
	syncIndex(v)

	// 3. Raw/wiki consistency
	cleanRawWikiOrphans(v)

	// 4. Log orphan pages
	orphans, err := db.FindOrphans()
	if err != nil {
		slog.Error("hygiene: failed to find orphans", "error", err)
	} else {
		for _, slug := range orphans {
			slog.Warn("hygiene: orphan page (no inbound links)", "slug", slug)
		}
	}

	slog.Info("hygiene cycle complete")
}

// syncIndex performs bidirectional 3-direction sync between wiki files and index.md.
func syncIndex(v *vault.Vault) {
	// Build set of current index entries
	indexContent, err := v.ReadIndex()
	if err != nil {
		slog.Error("hygiene: failed to read index", "error", err)
		return
	}

	indexEntries := parseAllIndexEntries(indexContent)

	// Scan all wiki files on disk
	wikiFiles, err := v.ScanWikiDir()
	if err != nil {
		slog.Error("hygiene: failed to scan wiki dir", "error", err)
		return
	}

	diskSlugs := make(map[string]bool)
	for _, relPath := range wikiFiles {
		slug := store.SlugFromWikiRelPath(relPath)
		diskSlugs[slug] = true

		content, err := v.ReadFile(relPath)
		if err != nil {
			slog.Warn("hygiene: failed to read wiki file", "path", relPath, "error", err)
			continue
		}

		title := notes.ParseTitle(content)
		if title == "" {
			title = notes.ParseH1(content)
		}
		if title == "" {
			title = notes.TitleFromFilename(relPath)
		}
		tags := notes.ParseFrontmatter(content)

		existing, inIndex := indexEntries[slug]
		if !inIndex {
			// Direction 2: file exists, not in index → add
			if err := v.UpdateIndex(slug, title, tags); err != nil {
				slog.Error("hygiene: failed to add missing index entry", "slug", slug, "error", err)
			} else {
				slog.Info("hygiene: added missing index entry", "slug", slug)
			}
		} else if existing.title != title || !tagsEqual(existing.tags, tags) {
			// Direction 3: metadata drifted → update
			if err := v.RemoveFromIndex(slug); err != nil {
				slog.Error("hygiene: failed to remove drifted index entry", "slug", slug, "error", err)
				continue
			}
			if err := v.UpdateIndex(slug, title, tags); err != nil {
				slog.Error("hygiene: failed to update drifted index entry", "slug", slug, "error", err)
			} else {
				slog.Info("hygiene: synced drifted index entry", "slug", slug)
			}
		}
	}

	// Direction 1: index entry exists, file gone → remove
	for slug := range indexEntries {
		if !diskSlugs[slug] {
			if err := v.RemoveFromIndex(slug); err != nil {
				slog.Error("hygiene: failed to remove stale index entry", "slug", slug, "error", err)
			} else {
				slog.Info("hygiene: removed stale index entry", "slug", slug)
			}
		}
	}
}

// cleanRawWikiOrphans handles raw/wiki consistency (D14, D15).
func cleanRawWikiOrphans(v *vault.Vault) {
	// D14: raw file exists, no matching wiki → delete raw
	rawFiles, err := v.ScanRawDir()
	if err != nil {
		slog.Error("hygiene: failed to scan raw dir", "error", err)
		return
	}

	for _, rawPath := range rawFiles {
		slug := strings.TrimSuffix(filepath.Base(rawPath), ".md")
		if !v.FileHasContent("wiki/" + slug + ".md") {
			if err := v.DeleteFile(rawPath); err != nil {
				slog.Error("hygiene: failed to delete orphaned raw file", "path", rawPath, "error", err)
			} else {
				slog.Info("hygiene: deleted orphaned raw file", "slug", slug)
			}
		}
	}

	// D15: wiki exists, raw missing, footer has broken raw link → rewrite to URL
	wikiFiles, err := v.ScanWikiDir()
	if err != nil {
		slog.Error("hygiene: failed to scan wiki dir for footer check", "error", err)
		return
	}

	for _, wikiPath := range wikiFiles {
		slug := store.SlugFromWikiRelPath(wikiPath)
		rawPath := "raw/" + slug + ".md"
		if v.FileHasContent(rawPath) {
			continue
		}

		content, err := v.ReadFile(wikiPath)
		if err != nil {
			continue
		}

		if !vault.HasRawFooterLink(content, rawPath) {
			continue
		}

		url := vault.ParseFrontmatterURL(content)
		if url == "" {
			continue
		}

		if err := v.RewriteFooterLink(wikiPath, rawPath, url); err != nil {
			slog.Error("hygiene: failed to rewrite footer link", "path", wikiPath, "error", err)
		} else {
			slog.Info("hygiene: rewrote broken raw footer link", "slug", slug)
		}
	}
}

// generateAgentsMD generates AGENTS.md in the vault root with MCP tool docs and
// vault stats. readTools must match the in-process server's MCP_READ_TOOLS
// setting so the documented tools match the ones actually exposed.
func generateAgentsMD(db *store.Store, v *vault.Vault, readTools bool, strategy agentsmd.WebSearchStrategy) {
	stats, err := agentsmd.CollectStats(v, db)
	if err != nil {
		slog.Warn("failed to collect vault stats for AGENTS.md", "error", err)
		return
	}

	tools := mcpserver.RegisteredTools(readTools)
	content := agentsmd.Generate(tools, stats, strategy)

	written, err := agentsmd.WriteIfChanged(v.BasePath, content)
	if err != nil {
		slog.Warn("failed to write AGENTS.md", "error", err)
		return
	}
	if written {
		slog.Info("AGENTS.md updated")
	}
}

// hygiene index entry (local, avoids import cycle with autolink.go's indexEntry)
type hygieneIndexEntry struct {
	title string
	tags  []string
}

// parseAllIndexEntries parses all entries from index.md content into a map keyed by slug.
func parseAllIndexEntries(content string) map[string]hygieneIndexEntry {
	entries := make(map[string]hygieneIndexEntry)
	for _, line := range strings.Split(content, "\n") {
		// Parse: "- [[slug]] — Title [tag1, tag2]"
		if !strings.HasPrefix(line, "- [[") {
			continue
		}
		end := strings.Index(line, "]]")
		if end < 4 {
			continue
		}
		slug := line[4:end]

		// Extract title: after "]] — " up to " [" (tags bracket)
		rest := line[end+2:]
		title := ""
		tags := []string{}

		dashIdx := strings.Index(rest, " — ")
		if dashIdx >= 0 {
			afterDash := rest[dashIdx+len(" — "):]
			bracketIdx := strings.LastIndex(afterDash, " [")
			if bracketIdx >= 0 {
				title = afterDash[:bracketIdx]
				// Extract tags from [tag1, tag2]
				tagStr := afterDash[bracketIdx+2:]
				tagStr = strings.TrimSuffix(tagStr, "]")
				for _, t := range strings.Split(tagStr, ",") {
					t = strings.TrimSpace(t)
					if t != "" {
						tags = append(tags, t)
					}
				}
			} else {
				title = afterDash
			}
		}

		entries[slug] = hygieneIndexEntry{title: title, tags: tags}
	}
	return entries
}

// tagsEqual checks if two tag slices are equivalent (order-insensitive, duplicate-aware).
func tagsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	counts := make(map[string]int, len(a))
	for _, t := range a {
		counts[t]++
	}
	for _, t := range b {
		counts[t]--
		if counts[t] < 0 {
			return false
		}
	}
	return true
}
