package config

import (
	"maps"
	"os"
	"testing"
)

func runtimeEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"DEFAULT_BUDGET_KOPECKS", "MAX_BUDGET_KOPECKS", "DAILY_BUDGET_KOPECKS",
		"SEARCH_STAT_CONFIG", "YANDEX_API_KEY", "YANDEX_FOLDER_ID",
		"GOOGLE_TRENDS_ENABLED", "MARKETS", "MCP_ALLOWED_ORIGINS", "YANDEX_REGIONS", "YANDEX_MARKETS",
	} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MCP_AUTH_TOKEN", "test-agent-token")
}

func TestEnvironmentWithOnlyAgent(t *testing.T) {
	runtimeEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "0.0.0.0:8080" || len(cfg.Agents) != 1 || cfg.Agents[0].Key != "test-agent-token" ||
		cfg.Agents[0].ID == "" || cfg.Agents[0].KeyFile != "" || len(cfg.AllowedOrigins) != 0 {
		t.Fatal("missing or incorrect MCP settings")
	}
	if cfg.Wordstat.Enabled || !cfg.GoogleTrendsRSS.Enabled ||
		!maps.Equal(cfg.GoogleTrendsRSS.Markets, map[string]bool{"RU": true, "RS": true}) {
		t.Fatal("expected Google Trends only for RU and RS")
	}
}

func TestEnvironmentWordstatKeyOnly(t *testing.T) {
	runtimeEnv(t)
	t.Setenv("YANDEX_API_KEY", "test-provider-token")
	for _, folder := range []string{"unset", "empty"} {
		t.Run(folder, func(t *testing.T) {
			if folder == "empty" {
				t.Setenv("YANDEX_FOLDER_ID", "")
			}
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if !cfg.Wordstat.Enabled || cfg.Wordstat.Key != "test-provider-token" || cfg.Wordstat.FolderID != "" {
				t.Fatal("expected Wordstat with the service account's default folder")
			}
		})
	}
}

func TestEnvironmentProviders(t *testing.T) {
	runtimeEnv(t)
	t.Setenv("YANDEX_FOLDER_ID", "test-folder")
	t.Setenv("YANDEX_API_KEY", "test-provider-token")
	t.Setenv("GOOGLE_TRENDS_ENABLED", "true")
	t.Setenv("MARKETS", "RU, RS")
	t.Setenv("MCP_ALLOWED_ORIGINS", "https://agent.example, https://admin.example:8443")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(cfg.AllowedOrigins, map[string]bool{"https://agent.example": true, "https://admin.example:8443": true}) {
		t.Fatal("origin list was not applied")
	}
	w := cfg.Wordstat
	if !w.Enabled || w.FolderID != "test-folder" || w.Key != "test-provider-token" || w.KeyFile != "" ||
		!maps.Equal(w.Markets, map[string]Region{"RU": {ID: "225", Label: "Россия"}, "RS": {ID: "180", Label: "Сербия"}}) {
		t.Fatal("Wordstat access or country mapping incorrect")
	}
	if !cfg.GoogleTrendsRSS.Enabled || !maps.Equal(cfg.GoogleTrendsRSS.Markets, map[string]bool{"RU": true, "RS": true}) {
		t.Fatal("expected both markets to be enabled for Google Trends")
	}

	t.Setenv("GOOGLE_TRENDS_ENABLED", "false")
	t.Setenv("MARKETS", "RS,DE")
	t.Setenv("YANDEX_REGIONS", `{"RS":{"id":"456","label":"Сербия"},"DE":{"id":"567","label":"Германия"}}`)
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GoogleTrendsRSS.Enabled || !maps.Equal(cfg.Wordstat.Markets, map[string]Region{
		"RS": {ID: "456", Label: "Сербия"}, "DE": {ID: "567", Label: "Германия"},
	}) {
		t.Fatal("expected just the configured Wordstat markets")
	}
}

func TestEnvironmentGoogleOnlyMarket(t *testing.T) {
	runtimeEnv(t)
	t.Setenv("MARKETS", "DE")
	cfg, err := Load()
	if err != nil || cfg.Wordstat.Enabled || !maps.Equal(cfg.GoogleTrendsRSS.Markets, map[string]bool{"DE": true}) {
		t.Fatal("Google-only markets must not need Wordstat region IDs")
	}
}

func TestMixedMarketSubset(t *testing.T) {
	runtimeEnv(t)
	t.Setenv("YANDEX_API_KEY", "test-provider-token")
	t.Setenv("MARKETS", "RU,RS,DE")
	t.Setenv("YANDEX_MARKETS", "RU, RS")
	cfg, err := Load()
	if err != nil || len(cfg.Wordstat.Markets) != 2 || !cfg.GoogleTrendsRSS.Markets["DE"] {
		t.Fatal("expected Google only for DE", err)
	}
	for _, v := range []string{"RU,US", "RU,RU", "", "ru"} {
		t.Setenv("YANDEX_MARKETS", v)
		assertField(t, "YANDEX_MARKETS")
	}
}

func TestEnvironmentInvalid(t *testing.T) {
	for _, tc := range []struct{ name, key, value, field string }{
		{"empty agent", "MCP_AUTH_TOKEN", "", "MCP_AUTH_TOKEN"},
		{"whitespace agent", "MCP_AUTH_TOKEN", "   ", "MCP_AUTH_TOKEN"},
		{"token with prefix", "MCP_AUTH_TOKEN", "Bearer secret", "MCP_AUTH_TOKEN"},
		{"token with newline", "MCP_AUTH_TOKEN", "test\nprivate", "MCP_AUTH_TOKEN"},
		{"key collision", "YANDEX_API_KEY", "test-agent-token", "YANDEX_API_KEY"},
		{"key missing", "YANDEX_API_KEY", "", "YANDEX_API_KEY"},
		{"key with newline", "YANDEX_API_KEY", "test\rprivate", "YANDEX_API_KEY"},
		{"folder with whitespace", "YANDEX_FOLDER_ID", "private folder", "YANDEX_FOLDER_ID"},
		{"invalid switch", "GOOGLE_TRENDS_ENABLED", "perhaps", "GOOGLE_TRENDS_ENABLED"},
		{"broken origin", "MCP_ALLOWED_ORIGINS", "https://editor.example/private", "MCP_ALLOWED_ORIGINS"},
		{"http origin", "MCP_ALLOWED_ORIGINS", "http://editor.example", "MCP_ALLOWED_ORIGINS"},
		{"invalid market", "MARKETS", "ru", "MARKETS"},
		{"empty market", "MARKETS", "RU,,RS", "MARKETS"},
		{"empty list", "MARKETS", "", "MARKETS"},
		{"duplicate market", "MARKETS", "RS, RS", "MARKETS"},
		{"missing mapping", "MARKETS", "RU,DE", "YANDEX_REGIONS"},
		{"non-JSON mapping", "YANDEX_REGIONS", "private", "YANDEX_REGIONS"},
		{"unknown field", "YANDEX_REGIONS", `{"RU":{"id":"1","label":"Россия","extra":0}}`, "YANDEX_REGIONS"},
		{"incomplete mapping", "YANDEX_REGIONS", `{"RU":{"id":"1"}}`, "YANDEX_REGIONS"},
		{"unlisted market", "YANDEX_REGIONS", `{"DE":{"id":"1","label":"Германия"}}`, "YANDEX_REGIONS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtimeEnv(t)
			t.Setenv("YANDEX_FOLDER_ID", "test-folder")
			t.Setenv("YANDEX_API_KEY", "test-provider-token")
			t.Setenv(tc.key, tc.value)
			assertField(t, tc.field)
		})
	}
}

func TestFileConfigTakesPrecedence(t *testing.T) {
	runtimeEnv(t)
	t.Setenv("YANDEX_API_KEY", "test-agent-token")
	t.Setenv("MARKETS", "invalid")
	fixture(t, valid, "two")
	cfg, err := Load()
	if err != nil || len(cfg.Agents) != 2 || cfg.Agents[0].Key != "one" || cfg.Wordstat.Key != "provider-secret" {
		t.Fatal("environment must not override file configuration")
	}
	t.Setenv("SEARCH_STAT_CONFIG", "")
	assertField(t, "SEARCH_STAT_CONFIG")
}
