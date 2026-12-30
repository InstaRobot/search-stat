package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const valid = `{
 "listen":"127.0.0.1:8080",
 "allowed_origins":["https://editor.example:8443"],
 "agents":[{"id":"author","key_file":"keys/a"},{"id":"editor","key_file":"keys/b"}],
 "wordstat":{"enabled":true,"folder_id":"private-folder","key_file":"keys/provider",
 "markets":{"RU":{"id":"123","label":"Россия"}}},
 "google_trends_rss":{"enabled":true,"markets":["RU","RS"]}
}`

func fixture(t *testing.T, data, second string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "keys"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"config.json": data, "keys/a": "one\n", "keys/b": second, "keys/provider": "provider-secret\r\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "config.json")
	t.Setenv("SEARCH_STAT_CONFIG", path)
	return path
}

func TestLoad(t *testing.T) {
	path := fixture(t, valid, "two\n")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:8080" || !c.AllowedOrigins["https://editor.example:8443"] {
		t.Error("incorrect address or origins")
	}
	if len(c.Agents) != 2 || c.Agents[0].ID != "author" || c.Agents[0].KeyFile != filepath.Join(filepath.Dir(path), "keys/a") || c.Agents[0].Key != "one" || c.Agents[1].Key != "two" {
		t.Error("incorrect access records")
	}
	w := c.Wordstat
	if w.Status() != "configured" || w.Key != "provider-secret" || w.FolderID != "private-folder" || w.Markets["RU"] != (Region{ID: "123", Label: "Россия"}) {
		t.Error("incorrect Wordstat settings")
	}
	g := c.GoogleTrendsRSS
	if g.Status() != "configured" || len(g.Markets) != 2 || !g.Markets["RU"] || !g.Markets["RS"] {
		t.Error("incorrect RSS settings")
	}
}

func TestFileWordstatWithoutFolder(t *testing.T) {
	for name, folder := range map[string]string{"omitted": "", "empty": `"folder_id":"",`} {
		t.Run(name, func(t *testing.T) {
			fixture(t, strings.Replace(valid, `"folder_id":"private-folder",`, folder, 1), "two")
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if !cfg.Wordstat.Enabled || cfg.Wordstat.Key != "provider-secret" || cfg.Wordstat.FolderID != "" {
				t.Fatal("expected Wordstat without a folder override")
			}
		})
	}
}

func TestDisabled(t *testing.T) {
	fixture(t, `{"listen":"0.0.0.0:8080","allowed_origins":[],"agents":[{"id":"a","key_file":"keys/a"}],"wordstat":{"enabled":false,"key_file":"missing"},"google_trends_rss":{"enabled":false,"markets":["RS"]}}`, "two")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Wordstat.Status() != "not_configured" || c.GoogleTrendsRSS.Status() != "not_configured" || len(c.AllowedOrigins) != 0 {
		t.Error("expected disabled sources and empty origin list")
	}
}

func TestInvalid(t *testing.T) {
	for _, tc := range []struct{ name, old, new, field string }{
		{"unknown", "private-folder\",", "private-folder\",\"sensitive\":42,", "SEARCH_STAT_CONFIG"},
		{"trailing", "}\n}", "}\n} {}", "SEARCH_STAT_CONFIG"},
		{"port", "8080", "65536", "listen"},
		{"host", "127.0.0.1", "bad host", "listen"},
		{"insecure", "https:", "http:", "allowed_origins"},
		{"path", "8443", "8443/path", "allowed_origins"},
		{"credentials", "editor.example", "private@editor.example", "allowed_origins"},
		{"empty agents", `[{"id":"author","key_file":"keys/a"},{"id":"editor","key_file":"keys/b"}]`, "[]", "agents"},
		{"duplicate id", "author", "editor", "agents.id"},
		{"missing", "keys/a", "private-path", "agents.key_file"},
		{"same file", "keys/b", "keys/a", "agents.key_file"},
		{"folder", "private-folder", " ", "wordstat.folder_id"},
		{"provider key", "keys/provider", "", "wordstat.key_file"},
		{"region", "Россия", " ", "wordstat.markets"},
		{"no mapping", `{"RU":{"id":"123","label":"Россия"}}`, "{}", "wordstat.markets"},
		{"market", "RS", "rs", "google_trends_rss.markets"},
		{"empty markets", `["RU","RS"]`, "[]", "google_trends_rss.markets"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture(t, strings.Replace(valid, tc.old, tc.new, 1), "two")
			assertField(t, tc.field)
		})
	}
	for _, key := range []string{"", "\n", "one", "one\r\n", "two\n\n", " two ", "a b", "t\two"} {
		fixture(t, valid, key)
		assertField(t, "agents.key_file")
	}
	for _, path := range []string{"", "relative.json", filepath.Join(t.TempDir(), "missing")} {
		t.Setenv("SEARCH_STAT_CONFIG", path)
		assertField(t, "SEARCH_STAT_CONFIG")
	}
}

func assertField(t *testing.T, field string) {
	t.Helper()
	c, err := Load()
	if c != nil || err == nil || err.Error() != field {
		t.Errorf("expected only %s, got %v", field, err)
	}
}

func TestProviderKeyMustDifferFromAgentKeys(t *testing.T) {
	fixture(t, valid, "provider-secret\n")
	assertField(t, "wordstat.key_file")
}
