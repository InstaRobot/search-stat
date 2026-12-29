package access

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/InstaRobot/search-stat/internal/config"
)

const allowed = "https://client.example"

func TestAccessAfterRestart(t *testing.T) {
	dir := t.TempDir()
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("SEARCH_STAT_CONFIG", filepath.Join(dir, "config.json"))
	write("a", "secret-a\n")
	write("b", "secret-b\n")
	load := func(agents string) *config.Config {
		t.Helper()
		write("config.json", fmt.Sprintf(`{"listen":"localhost:8080","allowed_origins":[%q],"agents":[%s]}`, allowed, agents))
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	const b = `{"id":"second","key_file":"b"}`
	before := load(`{"id":"first","key_file":"a"},` + b)
	after := load(b)
	for _, tc := range []struct {
		name          string
		cfg           *config.Config
		auth, origins []string
		status        int
		id            string
	}{
		{"server", before, []string{"Bearer secret-a"}, nil, 200, "first"},
		{"browser", before, []string{"Bearer secret-b"}, []string{allowed}, 200, "second"},
		{"revoked", after, []string{"Bearer secret-a"}, nil, 401, ""},
		{"retained", after, []string{"Bearer secret-b"}, nil, 200, "second"},
		{"missing", before, nil, nil, 401, ""},
		{"empty", before, []string{"Bearer "}, nil, 401, ""},
		{"wrong scheme", before, []string{"Basic secret-a"}, nil, 401, ""},
		{"wrong key", before, []string{"Bearer secret-c"}, nil, 401, ""},
		{"multiple keys", before, []string{"Bearer secret-a", "Bearer secret-b"}, nil, 401, ""},
		{"foreign", before, []string{"Bearer secret-a"}, []string{allowed + ".evil.example"}, 403, ""},
		{"empty origin", before, []string{"Bearer secret-a"}, []string{""}, 403, ""},
		{"multiple origins", before, []string{"Bearer secret-a"}, []string{allowed, "null"}, 403, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.NewReader("payload")
			req := httptest.NewRequest(http.MethodPost, "/mcp", body)
			for _, v := range tc.auth {
				req.Header.Add("Authorization", v)
			}
			for _, v := range tc.origins {
				req.Header.Add("Origin", v)
			}
			w := httptest.NewRecorder()
			calls := 0
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if got := AgentID(r.Context()); got != tc.id || got == "" {
					t.Errorf("agent = %q, want %q", got, tc.id)
				}
				if r.Header.Get("Authorization") != "" {
					t.Error("forwarded credentials")
				}
				data, err := io.ReadAll(r.Body)
				if err != nil || string(data) != "payload" {
					t.Error("expected intact body")
				}
				w.WriteHeader(http.StatusOK)
			})
			Middleware(tc.cfg, next).ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Errorf("status = %d, want %d", w.Code, tc.status)
			}
			if tc.status == 200 {
				if calls != 1 {
					t.Errorf("calls = %d", calls)
				}
				return
			}
			if calls != 0 || body.Len() != len("payload") {
				t.Error("denied request reached handler or consumed body")
			}
			if tc.status == 401 && w.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Error("missing Bearer challenge")
			}
			if strings.Contains(fmt.Sprint(w.Header(), w.Body.String()), "secret-") {
				t.Error("leaked credentials")
			}
		})
	}
}
