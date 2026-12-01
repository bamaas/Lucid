package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestLoadConfig_JinaAPIKey verifies JINA_API_KEY: optional, empty by default,
// whitespace-only treated as unset, surrounding whitespace trimmed.
func TestLoadConfig_JinaAPIKey(t *testing.T) {
	t.Setenv("ENRICH_BASE_URL", "http://enrich.test/v1")
	t.Setenv("VAULT_PATH", "/tmp/test")
	t.Setenv("ENRICH_MODEL", "test-model")

	tests := []struct {
		name string
		env  string
		want string
	}{
		{name: "unset means anonymous", env: "", want: ""},
		{name: "whitespace only treated as unset", env: "   ", want: ""},
		{name: "whitespace trimmed", env: " abc ", want: "abc"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("JINA_API_KEY", tt.env)
			cfg, err := loadConfig(false, false)
			if err != nil {
				t.Fatalf("loadConfig: %v", err)
			}
			if cfg.jinaAPIKey != tt.want {
				t.Errorf("JINA_API_KEY=%q: jinaAPIKey=%q, want %q", tt.env, cfg.jinaAPIKey, tt.want)
			}
		})
	}
}

// TestNewScraper_LogsKeyConfiguredWithoutLeakingKey verifies that a
// configured Jina API key produces the "jina api key configured" log line
// and that the key itself never appears in the log output.
func TestNewScraper_LogsKeyConfiguredWithoutLeakingKey(t *testing.T) {
	const secret = "jina_secret_xyz"
	logs := captureLogs(t, slog.LevelDebug)

	sc := newScraper(&config{jinaAPIKey: secret})

	if sc == nil {
		t.Fatal("newScraper returned nil")
	}
	logged := logs.String()
	if !strings.Contains(logged, "jina api key configured") {
		t.Errorf("expected log line %q; log output: %q", "jina api key configured", logged)
	}
	if strings.Contains(logged, secret) {
		t.Errorf("newScraper logged the Jina API key; log output: %q", logged)
	}
}

// TestNewScraper_NoKeyNoLog verifies that an empty/unset Jina API key
// produces no "jina api key configured" log line.
func TestNewScraper_NoKeyNoLog(t *testing.T) {
	logs := captureLogs(t, slog.LevelInfo)

	newScraper(&config{jinaAPIKey: ""})

	if strings.Contains(logs.String(), "jina api key configured") {
		t.Errorf("unexpected %q log line for an unset key; log output: %q", "jina api key configured", logs.String())
	}
}

// TestNewScraper_SendsBearerToken proves the Jina API key wiring end-to-end:
// the *scraper.Scraper returned by newScraper actually sends the key as a
// Bearer token when scraping, not just that the log line was emitted.
func TestNewScraper_SendsBearerToken(t *testing.T) {
	const secret = "jina_secret_xyz"
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(strings.Repeat("article content ", 20)))
	}))
	defer srv.Close()

	sc := newScraper(&config{jinaAPIKey: secret})
	sc.SetBaseURL(srv.URL + "/")

	if _, err := sc.Scrape(context.Background(), "https://example.com/article"); err != nil {
		t.Fatalf("Scrape: %v", err)
	}
	if want := "Bearer " + secret; gotAuth != want {
		t.Errorf("Authorization = %q, want %q", gotAuth, want)
	}
}
