package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"

	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/mcpserver"
)

func TestReleaseMarket(t *testing.T) {
	for market, id := range map[string]string{"RU": "123", "RS": "456"} {
		t.Run(market, func(t *testing.T) {
			s := fixture(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/v2/wordstat/getRegionsTree":
					return response(`{"regions":[{"id":"123","label":"Россия"},{"id":"456","label":"Сербия"}]}`), nil
				case "/v2/wordstat/topRequests":
					var q struct {
						Regions []string
						Phrase  string
					}
					if err := json.NewDecoder(r.Body).Decode(&q); err != nil || len(q.Regions) != 1 || q.Regions[0] != id || q.Phrase != `"[!mobile !internet]"` {
						return nil, fmt.Errorf("unexpected exact request: %+v (%v)", q, err)
					}
					return response(`{"totalCount":"20","results":[{"phrase":"mobile internet","count":"7"}],"associations":[]}`), nil
				case "/trending/rss":
					if r.URL.Query().Get("geo") == market {
						return response(fmt.Sprintf(`<rss version="2.0"><channel><link>https://trends.google.com/trending/rss?geo=%s</link><item><title>mobile internet</title></item></channel></rss>`, market)), nil
					}
				}
				return nil, fmt.Errorf("unexpected fixture request %s", r.URL)
			})
			s.Config.Markets["RS"] = config.Region{ID: "456", Label: "Сербия"}
			s.FeedConfig.Markets["RS"] = true
			cfg := &config.Config{Agents: []config.AccessKey{{ID: "http", Key: "http-test"}}}
			server := httptest.NewTLSServer(mcpserver.New(cfg, s))
			defer server.Close()
			m := rawCall(t, server, "keyword_metrics", object{"market": market, "phrases": []string{"mobile internet"}, "match": "exact", "window": "rolling_30d", "budget_kopecks": 2})
			if m["market"] != market || m["status"] != "ok" || m["rows"].([]any)[0].(object)["count_30d"] != float64(7) {
				t.Fatalf("exact: %v", m)
			}
			g := rawCall(t, server, "google_trending_now", object{"market": market})
			if g["market"] != market || g["status"] != "ok" || g["items"].([]any)[0].(object)["title"] != "mobile internet" {
				t.Fatalf("rss: %v", g)
			}
		})
	}
}

func TestAC026_ReleaseReport(t *testing.T) {
	for _, tc := range []struct {
		name, rs, status string
		fail             bool
	}{
		{"both", "--- PASS: TestReleaseMarket/RS (0.01s)", "pass", false},
		{"missing", "", "fail", true},
		{"failed", "--- FAIL: TestReleaseMarket/RS (0.01s)", "fail", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stub := "#!/bin/sh\necho '    --- PASS: TestReleaseMarket/RU (0.01s)'\necho '    " + tc.rs + "'\n"
			if tc.name == "failed" {
				stub += "exit 1\n"
			}
			if err := os.WriteFile(dir+"/go", []byte(stub), 0700); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", "../../scripts/release-check.sh")
			cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}
			out, err := cmd.Output()
			want := "RU fixtures=pass live=unverified live_calls=0\nRS fixtures=" + tc.status + " live=unverified live_calls=0\nrelease=blocked\n"
			if (err != nil) != tc.fail || string(out) != want {
				t.Fatalf("report %q, err=%v", out, err)
			}
		})
	}
}
