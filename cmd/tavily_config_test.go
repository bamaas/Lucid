package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"lucidvault/internal/scraper"
)

const tavilyEnabledLog = "tavily extract enabled as last scrape step"

// TestLoadConfig_TavilyAPIKey verifies TAVILY_API_KEY: optional, empty by
// default, whitespace-only treated as unset, surrounding whitespace trimmed.
func TestLoadConfig_TavilyAPIKey(t *testing.T) {
	t.Setenv("ENRICH_BASE_URL", "http://enrich.test/v1")
	t.Setenv("VAULT_PATH", "/tmp/test")
	t.Setenv("ENRICH_MODEL", "test-model")

	tests := []struct {
		name string
		env  string
		want string
	}{
		{name: "unset means Tavily disabled", env: "", want: ""},
		{name: "whitespace only treated as unset", env: "  ", want: ""},
		{name: "whitespace trimmed", env: " tk ", want: "tk"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TAVILY_API_KEY", tt.env)
			cfg, err := loadConfig(false, false)
			if err != nil {
				t.Fatalf("loadConfig: %v", err)
			}
			if cfg.tavilyAPIKey != tt.want {
				t.Errorf("TAVILY_API_KEY=%q: tavilyAPIKey=%q, want %q", tt.env, cfg.tavilyAPIKey, tt.want)
			}
		})
	}
}

// TestNewScraper_TavilyLogsEnabledWithoutLeakingKey verifies that a
// configured Tavily API key produces the "tavily extract enabled" log line
// and that the key itself never appears in the log output.
func TestNewScraper_TavilyLogsEnabledWithoutLeakingKey(t *testing.T) {
	const secret = "tvly-secret-xyz"
	logs := captureLogs(t, slog.LevelDebug)

	sc := newScraper(&config{tavilyAPIKey: secret})

	if sc == nil {
		t.Fatal("newScraper returned nil")
	}
	logged := logs.String()
	if !strings.Contains(logged, tavilyEnabledLog) {
		t.Errorf("expected log line %q; log output: %q", tavilyEnabledLog, logged)
	}
	if strings.Contains(logged, secret) {
		t.Errorf("newScraper logged the Tavily API key; log output: %q", logged)
	}
}

// TestNewScraper_TavilyNoKeyNoLog verifies that an unset Tavily API key
// produces no "tavily extract enabled" log line.
func TestNewScraper_TavilyNoKeyNoLog(t *testing.T) {
	logs := captureLogs(t, slog.LevelDebug)

	newScraper(&config{tavilyAPIKey: ""})

	if strings.Contains(logs.String(), tavilyEnabledLog) {
		t.Errorf("unexpected %q log line for an unset key; log output: %q", tavilyEnabledLog, logs.String())
	}
}

// TestNewScraper_WiresTavilyAPIKeyOntoScraper proves the Tavily API key
// wiring end-to-end: that newScraper's sc.SetTavilyAPIKey(cfg.tavilyAPIKey)
// call actually reaches the returned *scraper.Scraper, not just that the log
// line in TestNewScraper_TavilyLogsEnabledWithoutLeakingKey (which is driven
// directly by cfg.tavilyAPIKey, not by the scraper) fires. Every earlier
// chain step (jina, github, direct, wayback) is forced to fail so the chain
// actually reaches Tavily, and the Tavily stub's request is inspected for
// the Bearer token newScraper should have wired on.
func TestNewScraper_WiresTavilyAPIKeyOntoScraper(t *testing.T) {
	const secret = "tvly-secret-wiring-check"

	jina := httptest.NewServer(http.HandlerFunc(statusHandlerFunc(http.StatusInternalServerError)))
	defer jina.Close()
	notFound := httptest.NewServer(http.NotFoundHandler())
	defer notFound.Close()

	var tavilyCalls atomic.Int32
	var gotAuth string
	tavily := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tavilyCalls.Add(1)
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"results":[],"failed_results":[]}`)
	}))
	defer tavily.Close()

	sc := newScraper(&config{tavilyAPIKey: secret})
	sc.SetBaseURL(jina.URL + "/")
	sc.SetGitHubBaseURL(notFound.URL)
	sc.SetWaybackBaseURL(notFound.URL)
	sc.SetDirectClient(&http.Client{Transport: failingTransport{}})
	sc.SetTavilyBaseURL(tavily.URL)

	_, err := sc.Scrape(context.Background(), "https://example.com/article")
	if err == nil {
		t.Fatal("Scrape: expected an error (the Tavily stub returns no content), got nil")
	}
	if !errors.Is(err, scraper.ErrScrapeFailed) {
		t.Errorf("errors.Is(err, scraper.ErrScrapeFailed) = false; err = %v", err)
	}
	if n := tavilyCalls.Load(); n != 1 {
		t.Errorf("Tavily calls = %d, want exactly 1 — deleting newScraper's SetTavilyAPIKey call would leave this at 0", n)
	}
	if want := "Bearer " + secret; gotAuth != want {
		t.Errorf("Tavily Authorization = %q, want %q — newScraper must wire cfg.tavilyAPIKey onto the scraper", gotAuth, want)
	}
}

// statusHandlerFunc returns a handler that replies with code and no body.
func statusHandlerFunc(code int) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
}
