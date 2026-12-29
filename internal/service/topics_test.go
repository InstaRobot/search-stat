package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

type topicClient struct {
	metricsClient
	tops     []string
	feedFail bool
}

func (c *topicClient) RSS(_ context.Context, l *budget.Ledger, _ string) ([]byte, *provider.Failure) {
	r, _ := l.Reserve(budget.RSS)
	r.Send()
	r.Settle(budget.Charged)
	if c.feedFail {
		return nil, &provider.Failure{Code: model.ProviderTimeout}
	}
	return []byte(`<rss version="2.0"><channel><link>https://trends.google.com/trending/rss?geo=RU</link><item><title>чай 1</title></item><item><title>ЧАЙ 1</title></item><item><title>чай !оператор</title></item><item><title>кофе</title></item></channel></rss>`), nil
}
func (c *topicClient) Wordstat(ctx context.Context, l *budget.Ledger, m budget.Method, p []byte) ([]byte, *provider.Failure) {
	if m == budget.Tree {
		return c.metricsClient.Wordstat(ctx, l, m, p)
	}
	r, code := l.Reserve(m)
	if code != "" {
		return nil, &provider.Failure{Code: code}
	}
	r.Send()
	r.Settle(budget.Charged)
	var q struct{ Phrase string }
	if err := json.Unmarshal(p, &q); err != nil {
		c.t.Fatal(err)
	}
	rows := []map[string]string{}
	if m == budget.Top {
		c.tops = append(c.tops, q.Phrase)
		for i := 1; i <= 20; i++ {
			rows = append(rows, map[string]string{"phrase": fmt.Sprint("чай ", i), "count": fmt.Sprint(i)})
		}
		b, _ := json.Marshal(map[string]any{"results": rows, "totalCount": "500", "associations": []string{}})
		return b, nil
	}
	if l.Usage().Dynamics <= 3 {
		return nil, &provider.Failure{Code: model.ProviderTimeout}
	}
	for i := 0; i < 24; i++ {
		rows = append(rows, map[string]string{"date": time.Date(2024, time.Month(12+i), 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339), "count": fmt.Sprint(i + 1)})
	}
	b, _ := json.Marshal(map[string]any{"results": rows})
	return b, nil
}
func topicFixture(t *testing.T) (TopicsService, *topicClient, TopicsInput) {
	m := metricsFixture(t)
	c := &topicClient{metricsClient: metricsClient{t}}
	m.Client = c
	in := TopicsInput{Market: "RU", Seeds: []string{"чай"}, MaxDepth: 1}
	in.TrendFilter.Language = "ru"
	return TopicsService{m, c, config.GoogleTrendsRSS{Source: config.Source{Enabled: true}, Markets: map[string]bool{"RU": true}}}, c, in
}
func TestTopicHistory(t *testing.T) {
	s, c, in := topicFixture(t)
	in.IncludeGoogleTrends = true
	got := s.TopicCandidates(t.Context(), budget.New(nil, 22), in)
	if got.Status != model.Partial || len(got.Issues) != 3 || got.Coverage != (Coverage{20, 20, 20, 17, 3, 1}) || got.Usage.EstimatedKopecks != 44 || got.Usage.RSS != 1 || !slices.Equal(c.tops, []string{"чай", "чай 1"}) {
		t.Fatal(got, c.tops)
	}
	if len(got.Rankings["overall"]) != 10 || len(got.Candidates) != 20 {
		t.Fatal(got.Rankings)
	}
	for i, row := range got.Candidates {
		if i < 3 && (row.History != model.Failed || !slices.Contains(row.Reasons, string(model.ProviderTimeout))) {
			t.Fatal(row)
		}
		if i >= 3 && row.History != model.Ready {
			t.Fatal(row)
		}
	}
	origins := got.Candidates[19].Origins
	if !slices.ContainsFunc(origins, func(o model.Origin) bool { return o.Kind == model.RSS && *o.MatchedTerm == "чай" }) {
		t.Fatal(origins)
	}
}
func TestTopicsOptionalFeed(t *testing.T) {
	for _, on := range []bool{false, true} {
		s, c, in := topicFixture(t)
		in.Rankings = []string{"popular"}
		in.IncludeGoogleTrends = on
		c.feedFail = true
		got := s.TopicCandidates(t.Context(), budget.New(nil, 1), in)
		if got.TopicsData == nil || got.Usage.Dynamics != 0 || got.Coverage.Admitted != 20 || len(got.Rankings) != 1 {
			t.Fatal(got)
		}
		if on {
			if got.Status != model.Partial || got.Usage.RSS != 1 || len(got.Issues) != 1 || got.Issues[0].Source != model.GoogleTrendsRSS {
				t.Fatal(got)
			}
		} else if got.Status != model.OK || got.Usage.RSS != 0 {
			t.Fatal(got)
		}
	}
}
func TestTopicsLimits(t *testing.T) {
	s, _, in := topicFixture(t)
	got := s.TopicCandidates(t.Context(), budget.New(nil, 2), in)
	if got.Status != model.Partial || got.Usage.PaidCalls != 2 || got.Coverage.HistoryAttempted != 1 || !slices.Contains(got.StopReasons, "call_limit") {
		t.Fatal(got)
	}
	in.HistoryLimit = new(0)
	got = s.TopicCandidates(t.Context(), budget.New(nil, 20), in)
	if got.Status != model.Partial || len(got.Issues) == 0 || got.Usage.Dynamics != 0 || got.Coverage.Unverified != 20 {
		t.Fatal(got)
	}
	in.Rankings = []string{"popular"}
	in.RankingPriority = "overall"
	got = s.TopicCandidates(t.Context(), budget.New(nil, 20), in)
	if got.Status != model.Error || got.Usage.Top != 0 {
		t.Fatal(got)
	}
}
