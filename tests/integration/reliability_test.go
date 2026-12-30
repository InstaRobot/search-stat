package integration

import (
	"net/http"
	"slices"
	"testing"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/service"
)

func TestStopWordstatBatch(t *testing.T) {
	for _, tc := range []struct {
		status           int
		code             model.Code
		retry, uncertain bool
	}{
		{401, "provider_denied", false, false}, {403, "provider_denied", false, false}, {429, "rate_limited", true, true},
		{400, "provider_rejected", false, true}, {404, "provider_rejected", false, true}, {302, "provider_rejected", false, true},
	} {
		for _, tool := range []string{"topics", "metrics", "ideas"} {
			attempts := 0
			s := fixture(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/v2/wordstat/getRegionsTree" {
					return normal(r)
				}
				attempts++
				if attempts == 1 {
					return normal(r)
				}
				resp := response("")
				resp.StatusCode = tc.status
				return resp, nil
			})
			l := budget.New(nil, 5)
			seeds := []string{"first", "second", "third"}
			var got service.Result
			switch tool {
			case "topics":
				result := s.TopicCandidates(t.Context(), l, topics(seeds...))
				if result.TopicsData == nil || len(result.Candidates) != 1 || !slices.Contains(result.StopReasons, string(tc.code)) {
					t.Errorf("topics %d: %+v", tc.status, result.TopicsData)
				}
				got = result.Result
			case "metrics":
				result := s.KeywordMetrics(t.Context(), l, service.MetricsInput{Market: "RU", Phrases: seeds, Window: "rolling_30d"})
				if result.MetricsData == nil || len(result.Rows) != 3 || result.Rows[2].Reason == nil || *result.Rows[2].Reason != tc.code {
					t.Errorf("metrics %d: %+v", tc.status, result.MetricsData)
				}
				got = result.Result
			case "ideas":
				got = s.KeywordIdeas(t.Context(), l, service.IdeasInput{Market: "RU", Seeds: seeds}).Result
			}
			wantIssues := 1
			if tc.uncertain {
				wantIssues++
			}
			if attempts != 2 || got.Status != model.Partial || len(got.Issues) != wantIssues || got.Issues[0].Code != tc.code || got.Issues[0].Retryable != tc.retry || got.Usage.Uncertain != tc.uncertain {
				t.Errorf("%s %d: attempts=%d %+v", tool, tc.status, attempts, got)
			}
		}
	}
}

func TestStopWordstatHistory(t *testing.T) {
	s := fixture(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v2/wordstat/dynamics" {
			return normal(r)
		}
		resp := response("")
		resp.StatusCode = 403
		return resp, nil
	})
	in := topics("first", "second")
	in.Rankings = []string{"overall"}
	got := s.TopicCandidates(t.Context(), budget.New(nil, 5), in)
	if got.Status != model.Partial || got.Usage.Dynamics != 1 || got.Candidates[0].History != model.Failed || got.Candidates[1].History != model.Skipped || !slices.Contains(got.StopReasons, "provider_denied") {
		t.Fatal(got)
	}
}

func TestNoNetworkWhenNothingAffordable(t *testing.T) {
	server := testServer(t, normal, false)
	for tool, args := range map[string]object{
		"keyword_regions":  {"level": "cities", "phrase": "tea"},
		"keyword_ideas":    {"seeds": []string{"tea", "coffee"}},
		"keyword_metrics":  {"phrases": []string{"tea"}, "window": "rolling_30d"},
		"topic_candidates": {"seeds": []string{"tea"}, "include_google_trends": true},
	} {
		for _, tc := range []struct{ market, limit, want string }{{"DE", "budget_kopecks", "unsupported_market"}, {"RU", "budget_kopecks", "budget_exhausted"}, {"RU", "max_paid_calls", "call_limit"}} {
			args["market"], args[tc.limit] = tc.market, 0
			got := rawCall(t, server, tool, args)
			usage := got["usage"].(object)
			if issueCode(got) != tc.want || len(got["issues"].([]any)) != 1 || usage["tree"] != 0.0 || usage["rss"] != 0.0 || usage["paid_calls"] != 0.0 {
				t.Errorf("%s %v: %+v", tool, tc, got)
			}
			delete(args, tc.limit)
		}
	}
}

func TestTopicUpperBounds(t *testing.T) {
	server := testServer(t, normal, false)
	for name, n := range map[string]int{"candidate_limit": 1001, "history_limit": 1001, "max_depth": 11, "result_limit": 1001} {
		if r := rawRPC(t, server, "topic_candidates", object{"market": "RU", "seeds": []string{"tea"}, name: n}); r["isError"] != true || r["structuredContent"] != nil {
			t.Errorf("accepted %s=%d", name, n)
		}
	}
}
