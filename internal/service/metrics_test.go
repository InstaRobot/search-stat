package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

type metricsClient struct{ t *testing.T }

func (c metricsClient) Wordstat(_ context.Context, l *budget.Ledger, m budget.Method, p []byte) ([]byte, *provider.Failure) {
	r, code := l.Reserve(m)
	if code != "" {
		return nil, &provider.Failure{Code: code}
	}
	r.Send()
	r.Settle(budget.Charged)
	if m == budget.Tree {
		return []byte(`{"regions":[{"id":"123","label":"Россия"}]}`), nil
	}
	if m == budget.Dynamics {
		return []byte(`{"results":[{"date":"2026-11-01T00:00:00Z","count":"0"}]}`), nil
	}
	var q struct{ NumPhrases string }
	if m != budget.Top || json.Unmarshal(p, &q) != nil || q.NumPhrases != "50" {
		c.t.Fatalf("unexpected request %v %s", m, p)
	}
	return []byte(`{"totalCount":"999","results":[{"phrase":"интернет мобильный","count":"81"},{"phrase":"мобильный интернет цена","count":"34"},{"phrase":"БЕЛЫЙ  кот","count":"0"},{"phrase":"Чай","count":"17"}],"associations":[{"phrase":"мобильный интернет","count":"45"}]}`), nil
}

func metricsFixture(t *testing.T) MetricsService {
	return MetricsService{
		Client: metricsClient{t},
		Config: config.Wordstat{
			Source:  config.Source{Enabled: true},
			Markets: map[string]config.Region{"RU": {ID: "123", Label: "Россия"}},
		},
		Now: func() time.Time { return time.Date(2026, 12, 29, 18, 0, 0, 0, time.FixedZone("CET", 3600)) },
	}
}

func TestRollingSuccess(t *testing.T) {
	got := metricsFixture(t).KeywordMetrics(t.Context(), budget.New(nil, 1), MetricsInput{Window: "rolling_30d", Market: "RU", Match: "exact", Phrases: []string{"чай"}})
	if got.Status != model.OK || got.Source != model.Wordstat || got.Rows[0].Expression != `"[!чай]"` || *got.Rows[0].Count30D != 999 {
		t.Fatal(got)
	}
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"issues":[]`, `"points":[]`, `"reason":null`, `"period":null`, `"range":null`} {
		if !strings.Contains(string(b), field) {
			t.Fatalf("missing %s in %s", field, b)
		}
	}
}

func TestRollingExact(t *testing.T) {
	phrases := []string{"белый кот", "чай", "мобильный интернет", "ЧАЙ"}
	got := metricsFixture(t).KeywordMetrics(t.Context(), budget.New(nil, 10), MetricsInput{Window: "rolling_30d", Market: "RU", Phrases: phrases, Match: "exact"})
	u := got.Usage
	if u.Tree != 1 || u.Top != 3 || u.Dynamics != 0 || u.RSS != 0 || u.PaidCalls != 3 || u.EstimatedKopecks != 6 {
		t.Fatal(u)
	}
	if got.Status != model.OK || got.RetrievedAt != "2026-12-29T17:00:00Z" || len(got.Issues) != 0 || len(got.Rows) != 4 {
		t.Fatal(got)
	}
	for i, row := range got.Rows {
		// Rows report 0, 17 and a reordered 81. None of them is the exact count.
		if row.Phrase != phrases[i] || row.Window != "rolling_30d" || row.Points == nil || row.Reason != nil || row.Count30D == nil || *row.Count30D != 999 {
			t.Fatal(row)
		}
	}
	if got.Rows[2].Expression != `"[!мобильный !интернет]"` {
		t.Fatal(got.Rows[2])
	}
}

type fixedTop struct {
	metricsClient
	body string
}

func (c fixedTop) Wordstat(ctx context.Context, l *budget.Ledger, m budget.Method, p []byte) ([]byte, *provider.Failure) {
	data, fail := c.metricsClient.Wordstat(ctx, l, m, p)
	if m == budget.Top && fail == nil {
		data = []byte(c.body)
	}
	return data, fail
}

// Wordstat omits totalCount when it found no exact demand. The broad row must
// not stand in for it: on the live API "kredit" returned 28 this way.
func TestExactNeverReportsBroadRow(t *testing.T) {
	s := metricsFixture(t)
	s.Client = fixedTop{metricsClient{t}, `{"results":[{"phrase":"чай","count":"28"}],"associations":[]}`}
	got := s.KeywordMetrics(t.Context(), budget.New(nil, 1), MetricsInput{Window: "rolling_30d", Market: "RU", Match: "exact", Phrases: []string{"чай"}})
	row := got.Rows[0]
	if row.Count30D != nil || row.Reason == nil || *row.Reason != model.MissingCount || got.Status != model.Partial ||
		len(got.Issues) != 1 || got.Issues[0].Code != model.MissingCount || got.Issues[0].Index == nil || *got.Issues[0].Index != 0 {
		t.Fatalf("%+v", got)
	}
	b, err := json.Marshal(got)
	if err != nil || !strings.Contains(string(b), `"count_30d":null`) {
		t.Fatal(string(b), err)
	}
}

func TestRollingTotalsAndLimit(t *testing.T) {
	for _, match := range []string{"", "phrase", "raw"} {
		got := metricsFixture(t).KeywordMetrics(t.Context(), budget.New(nil, 1), MetricsInput{Window: "rolling_30d", Market: "RU", Match: match, Phrases: []string{"чай", "кофе"}})
		if got.Status != model.Partial || got.Device != "all" || *got.Rows[0].Count30D != 999 || *got.Rows[1].Reason != model.CallLimit {
			t.Fatal(got)
		}
	}
}

func TestRollingValidation(t *testing.T) {
	for _, in := range []MetricsInput{{Market: "RU", Phrases: []string{"чай", "  "}}, {Market: "RU", Source: model.GoogleTrendsRSS, Phrases: []string{"чай"}}, {Market: "RS", Phrases: []string{"чай"}}} {
		in.Window = "rolling_30d"
		got := metricsFixture(t).KeywordMetrics(t.Context(), budget.New(nil, 10), in)
		if got.Status != model.Error || len(got.Issues) != 1 || got.Usage.Tree+got.Usage.PaidCalls != 0 {
			t.Fatal(got)
		}
	}
}

func TestKeywordHistory(t *testing.T) {
	s := metricsFixture(t)
	in := MetricsInput{Market: "RU", Phrases: []string{"чай"}, Window: "history", Period: "month", From: "2026-11-01", To: "2026-11-30"}
	run := func() MetricsResult { return s.KeywordMetrics(t.Context(), budget.New(nil, 1), in) }
	got := run()
	if got.Status != model.OK || got.Usage.Dynamics != 1 || got.Usage.Top != 0 || got.Usage.EstimatedKopecks != 2 || *got.Period != "month" || got.Range.From != in.From || got.Range.To != in.To || got.Rows[0].Window != "history" || got.Rows[0].Count30D != nil || *got.Rows[0].Points[0].Count != 0 {
		t.Fatal(got)
	}
	in.From = "2026-10-01"
	got = run()
	if got.Status != model.Partial || *got.Rows[0].Reason != model.MissingPeriod || *got.Issues[0].Index != 0 {
		t.Fatal(got)
	}
	in.Match = "exact"
	if got = run(); got.Usage.Tree != 0 || got.Issues[0].Code != model.UnsupportedMatch {
		t.Fatal(got)
	}
	in.Match = "broad"
	in.Window = "rolling_30d"
	if got = run(); got.Usage.Tree != 0 || got.Issues[0].Code != model.InvalidArgument {
		t.Fatal(got)
	}
}
