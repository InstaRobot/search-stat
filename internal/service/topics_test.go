package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/InstaRobot/search-stat/internal/analysis"
	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
	"github.com/InstaRobot/search-stat/internal/research"
	"github.com/InstaRobot/search-stat/internal/wordstat"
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
	if n := l.Usage().Dynamics; n <= 2 || n == 4 {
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
func TestDefaultGrowthBeyondTopTwenty(t *testing.T) {
	o, issue := (TopicsInput{Market: "RU", Seeds: []string{"чай"}}).options()
	if issue != nil {
		t.Fatal(issue)
	}
	used := 0
	o.Top = func(p string) (*wordstat.Top, model.Code) {
		used++
		top := &wordstat.Top{Parent: p}
		for rank := 1; rank <= 70; rank++ {
			row := wordstat.TopRow{Phrase: fmt.Sprint("чай ", rank), Count: int64(100000 / rank)}
			if rank <= 50 {
				top.Results = append(top.Results, row)
			} else {
				top.Associations = append(top.Associations, row)
			}
		}
		return top, ""
	}
	o.History = func(row *analysis.RankInput) (bool, model.Code) {
		used++
		growth := 0.
		switch row.Phrase {
		case "чай 30", "чай 45", "чай 60":
			growth = 200
		}
		row.ChangePct, row.YoYPct = &growth, &growth
		row.DeltaPrevious = new(int64(growth))
		return true, ""
	}
	result := research.Walk(t.Context(), []string{"чай"}, o)
	ranks, _ := analysis.Rank(result.Rows, o.Rank)
	var found []string
	for _, row := range result.Rows {
		if slices.Contains(ranks["growing"], row.ID) {
			found = append(found, row.Phrase)
		}
	}
	if !slices.Equal(found, []string{"чай 30", "чай 45"}) || used != 51 || result.Found != 50 {
		t.Fatal(found, used)
	}
	used = 0
	o.IncludeAssociations = true
	result = research.Walk(t.Context(), []string{"чай"}, o)
	related, _ := rankTopics(result.Rows[result.DirectCount:], o)
	if used != 71 || result.DirectCount != 50 || len(result.Rows) != 70 || !slices.Equal(related["growing"], []string{result.Rows[59].ID}) || result.Rows[59].Phrase != "чай 60" {
		t.Fatal(used, result.DirectCount, related)
	}
}

func TestCoverageDefaults(t *testing.T) {
	in := TopicsInput{Market: "RU", Seeds: []string{"чай"}}
	o, issue := in.options()
	if issue != nil || o.HistoryLimit != 100 || o.MaxDepth != 1 || !slices.Equal(o.Rankings, []string{"overall", "popular", "growing", "seasonal", "emerging", "possibly_new"}) {
		t.Fatal(o, issue)
	}
	s, _, in := topicFixture(t)
	in.MaxDepth = 0
	// Rare phrases often have no monthly counts. Spend on the largest first.
	skipped := func(c Topic) bool { return c.History == model.Skipped }
	for _, explicit := range []bool{true, false} {
		if explicit {
			in.HistoryLimit = new(3)
		} else {
			in.HistoryLimit = nil
		}
		r := s.TopicCandidates(t.Context(), budget.New(nil, 4), in)
		if r.Usage.Dynamics != 3 || r.Coverage.Unverified != 20-r.Coverage.HistoryComplete || slices.ContainsFunc(r.Candidates[:3], skipped) || slices.ContainsFunc(r.Candidates[3:], func(c Topic) bool { return !skipped(c) }) {
			t.Errorf("explicit history limit %v, coverage=%+v", explicit, r.Coverage)
		}
	}
}
func TestRoundedMetrics(t *testing.T) {
	if v := rounded(new(-0.001)); v == nil || *v != 0 || math.Signbit(*v) {
		t.Fatal("expected positive zero")
	}
	if v := rounded(new(24.0 / 13)); v == nil || *v != 1.85 {
		t.Fatal(v)
	}
}
func TestTopicHistory(t *testing.T) {
	s, c, in := topicFixture(t)
	in.IncludeGoogleTrends = true
	got := s.TopicCandidates(t.Context(), budget.New(nil, 22), in)
	if got.Status != model.Partial || len(got.Issues) != 4 || got.Issues[0].Code != model.LiteralOnly || got.Coverage != (Coverage{20, 20, 20, 17, 3, 4, 1}) || got.Usage.EstimatedKopecks != 44 || got.Usage.RSS != 1 || !slices.Equal(c.tops, []string{"чай", "чай 1"}) {
		t.Fatal(got, c.tops)
	}
	if len(got.Rankings["overall"]) != 10 || len(got.Candidates) != 20 {
		t.Fatal(got.Rankings)
	}
	for i, row := range got.Candidates {
		if (i < 2 || i == 3) && (row.History != model.Failed || !slices.Contains(row.Reasons, string(model.ProviderTimeout))) {
			t.Fatal(row)
		}
		if (i == 2 || i >= 4) && row.History != model.Ready {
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

func TestBlankTrendFilterBeforeLookup(t *testing.T) {
	for _, include := range []bool{true, false} {
		s, _, in := topicFixture(t)
		in.IncludeGoogleTrends = true
		terms := []string{"кофе", "\u2003\t\u00a0"}
		if include {
			in.TrendFilter.Include = terms
		} else {
			in.TrendFilter.Exclude = terms
		}
		got := s.TopicCandidates(t.Context(), budget.New(nil, 1), in)
		if got.Status != model.Error || len(got.Issues) != 1 || got.Issues[0].Code != model.InvalidArgument ||
			got.Usage.Tree+got.Usage.RSS+got.Usage.PaidCalls != 0 {
			t.Errorf("include=%t: %+v", include, got.Result)
		}
	}
}

func TestDuplicateSeedFailureIndex(t *testing.T) {
	for _, tc := range []struct {
		calls int
		code  model.Code
	}{
		{0, model.CallLimit},       // Top lookup rejected.
		{3, model.ProviderTimeout}, // Two unique seeds, then the first history fails.
	} {
		s, _, in := topicFixture(t)
		in.Seeds = []string{"чай 20", "кофе", " ЧАЙ  20 "}
		in.MinVolume = 20
		got := s.TopicCandidates(t.Context(), budget.New(nil, tc.calls), in)
		if len(got.Issues) != 1 || got.Issues[0].Code != tc.code || got.Issues[0].Index == nil || *got.Issues[0].Index != 0 {
			b, err := json.Marshal(got.Issues)
			t.Errorf("calls=%d: %s (%v)", tc.calls, b, err)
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

func TestExactCandidateLimit(t *testing.T) {
	s, _, in := topicFixture(t)
	in.Rankings = []string{"popular"}
	in.CandidateLimit = 1
	in.MinVolume = 20 // Only one of the twenty suggestions qualifies.
	run := func() TopicsResult { return s.TopicCandidates(t.Context(), budget.New(nil, 1), in) }
	got := run()
	if got.Status != model.OK || !slices.Equal(got.StopReasons, []string{"max_depth"}) || slices.Contains(got.Candidates[0].Reasons, "expansion_skipped") {
		t.Errorf("no work omitted: %v %v %v", got.Status, got.StopReasons, got.Candidates[0].Reasons)
	}
	in.MinVolume = 19
	got = run()
	if got.Status != model.Partial || !slices.Contains(got.StopReasons, "candidate_limit") || slices.Contains(got.Candidates[0].Reasons, "expansion_skipped") {
		t.Errorf("one omitted candidate: %v %v %v", got.Status, got.StopReasons, got.Candidates[0].Reasons)
	}
	in.MinVolume, in.MaxDepth = 20, 2
	got = run()
	if got.Status != model.Partial || !slices.Contains(got.Candidates[0].Reasons, "expansion_skipped") {
		t.Errorf("one omitted expansion: %v %v", got.Status, got.Candidates[0].Reasons)
	}
}

type historyClient struct {
	*topicClient
	timeout bool
}

func (c historyClient) Wordstat(ctx context.Context, l *budget.Ledger, m budget.Method, p []byte) ([]byte, *provider.Failure) {
	if m == budget.Top {
		_, fail := c.topicClient.Wordstat(ctx, l, m, p)
		if fail != nil {
			return nil, fail
		}
		return []byte(`{"totalCount":"10","results":[{"phrase":"!чай","count":"6"},{"phrase":"кофе","count":"4"}],"associations":[]}`), nil
	}
	if m != budget.Dynamics {
		return c.topicClient.Wordstat(ctx, l, m, p)
	}
	r, code := l.Reserve(m)
	if code != "" {
		return nil, &provider.Failure{Code: code}
	}
	if c.timeout {
		r.Release()
		return nil, &provider.Failure{Code: model.Deadline}
	}
	r.Send()
	r.Settle(budget.Charged)
	rows := make([]map[string]string, 24)
	for i := range rows {
		count := "3"
		if i == 21 {
			count = "6"
		}
		if i == 9 {
			count = "9007199254740991"
		}
		rows[i] = map[string]string{"date": time.Date(2024, time.Month(12+i), 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339), "count": count}
	}
	body, err := json.Marshal(map[string]any{"results": rows})
	if err != nil {
		c.t.Fatal(err)
	}
	return body, nil
}

func TestHistoryCountsDispatchesAndPreservesValidWindow(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		s, c, in := topicFixture(t)
		s.Client = historyClient{c, timeout}
		in.HistoryLimit = new(1)
		got := s.TopicCandidates(t.Context(), budget.New(nil, 2), in)
		if got.Coverage.HistoryAttempted != got.Usage.Dynamics || got.Status != model.Partial {
			t.Fatalf("attempts: %+v usage: %+v", got.Coverage, got.Usage)
		}
		row := got.Candidates[1]
		if timeout {
			if got.Usage.Dynamics != 0 || row.History != model.Skipped || !slices.Contains(got.StopReasons, "deadline") {
				t.Fatal(row, got.StopReasons)
			}
		} else if got.Usage.Dynamics != 1 || row.Changes.YearAgo != nil || row.Changes.YoYPct != nil ||
			row.Changes.ChangePct == nil || *row.Changes.ChangePct != 33.33 ||
			!slices.ContainsFunc(got.Issues, func(i model.Issue) bool { return i.Code == model.InvalidProviderData }) {
			t.Fatal(row, got.Issues)
		}
	}
}

type feedClient struct {
	*topicClient
	titles []string
}

func (c feedClient) RSS(context.Context, *budget.Ledger, string) ([]byte, *provider.Failure) {
	body := `<rss version="2.0"><channel>`
	for _, title := range c.titles {
		body += "<item><title>" + title + "</title></item>"
	}
	return []byte(body + "</channel></rss>"), nil
}

// An empty selection has three causes. The response must tell them apart.
func TestEmptyTrendSelection(t *testing.T) {
	for name, tc := range map[string]struct {
		seed    string
		titles  []string
		read    int
		literal bool
	}{
		"empty feed":         {"интернет", nil, 0, false},
		"unrelated feed":     {"интернет", []string{"футбол", "погода"}, 2, false},
		"unknown inflection": {"ипотека", []string{"ставки по ипотеке"}, 1, true},
	} {
		s, c, in := topicFixture(t)
		s.RSS = feedClient{c, tc.titles}
		in.Seeds, in.Rankings, in.IncludeGoogleTrends = []string{tc.seed}, []string{"popular"}, true
		got := s.TopicCandidates(t.Context(), budget.New(nil, 1), in)
		if got.TopicsData == nil || got.Status != model.OK || got.Coverage.RSSRead != tc.read || got.Coverage.RSSSelected != 0 {
			t.Errorf("%s: %+v", name, got)
			continue
		}
		if tc.literal != (len(got.Issues) == 1 && got.Issues[0].Code == model.LiteralOnly && strings.Contains(got.Issues[0].Message, tc.seed)) {
			t.Errorf("%s: issues %+v", name, got.Issues)
		}
	}
}

func TestLiteralWarningFitsSchema(t *testing.T) {
	words := make([]string, 100)
	for i := range words {
		words[i] = strings.Repeat("ы", 390) + strconv.Itoa(i)
	}
	if n := utf8.RuneCountInString(literalWarning(words).Message); n > 512 {
		t.Fatalf("message has %d characters", n)
	}
	if m := literalWarning([]string{"ипотека", "вклад"}).Message; !strings.Contains(m, "ипотека, вклад.") {
		t.Fatal(m)
	}
}
