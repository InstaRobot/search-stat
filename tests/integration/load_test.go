package integration

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPerformance(t *testing.T) {
	if os.Getenv("SEARCH_STAT_PERF") != "1" {
		t.Skip("set SEARCH_STAT_PERF=1 without -race")
	}
	server := testServer(t, func(r *http.Request) (*http.Response, error) {
		time.Sleep(20 * time.Millisecond)
		return normal(r)
	}, false)
	client := connect(t, server)
	seeds := make([]string, 25)
	for i := range seeds {
		seeds[i] = fmt.Sprintf("tea %d", i)
	}
	for _, tc := range []struct {
		name  string
		args  object
		paid  int
		limit time.Duration
	}{
		{"keyword_metrics", object{"market": "RU", "phrases": []string{"tea"}, "window": "rolling_30d"}, 1, time.Second},
		{"topic_candidates", object{"market": "RU", "seeds": seeds, "max_depth": 1, "rankings": []string{"popular"}, "max_paid_calls": 25}, 25, 5 * time.Second},
	} {
		params := &mcp.CallToolParams{Name: tc.name, Arguments: tc.args}
		var samples []time.Duration
		for i := -3; i < 20; i++ {
			start := time.Now()
			r, err := client.CallTool(t.Context(), params)
			elapsed := time.Since(start)
			if err != nil {
				t.Fatal(err)
			}
			data := checked(t, tc.name, asObject(t, r))
			if data["status"] != "ok" || data["usage"].(object)["paid_calls"] != float64(tc.paid) {
				t.Fatalf("%s: %v %v", tc.name, data["issues"], data["usage"])
			}
			if i >= 0 {
				samples = append(samples, elapsed)
			}
		}
		slices.Sort(samples)
		p95 := samples[18]
		t.Logf("%s paid=%d samples=20 p95=%v limit=%v", tc.name, tc.paid, p95, tc.limit)
		if p95 > tc.limit {
			t.Errorf("%s exceeded latency target", tc.name)
		}
	}
}
