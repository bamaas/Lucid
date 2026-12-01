package main

import (
	"log/slog"
	"strings"
	"testing"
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
