package main

import "testing"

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
