package integration

import (
	"net/http/httptest"
	"testing"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/mcpserver"
)

func TestServerBudgets(t *testing.T) {
	cfg := &config.Config{Agents: []config.AccessKey{{ID: "http", Key: "http-test"}, {ID: "sdk", Key: "sdk-test"}}, Limits: budget.Policy{Default: new(int64(2)), Maximum: new(int64(4)), Daily: new(int64(6))}}
	server := httptest.NewTLSServer(mcpserver.New(cfg, fixture(t, normal)))
	t.Cleanup(server.Close)
	sdk := connect(t, server)
	args := object{"market": "RU", "seeds": []string{"a", "b", "c"}}
	check := func(result object, calls, trees float64) {
		t.Helper()
		u := result["usage"].(object)
		if u["paid_calls"] != calls || u["tree"] != trees || issueCode(result) != "budget_exhausted" {
			t.Fatal(result)
		}
	}
	check(rawCall(t, server, "keyword_ideas", args), 1, 1)
	args["budget_kopecks"] = 100
	check(rawCall(t, server, "keyword_ideas", args), 2, 1)
	check(rawCall(t, server, "topic_candidates", args), 0, 0)
	args["budget_kopecks"] = 2
	check(sdkCall(t, sdk, "keyword_ideas", args), 1, 1)
	if result := rawCall(t, server, "google_trending_now", object{"market": "RU"}); result["status"] != "ok" {
		t.Fatal(result)
	}
}
