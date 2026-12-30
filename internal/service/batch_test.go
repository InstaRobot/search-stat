package service

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

type outages struct {
	metricsClient
	method  budget.Method
	code    model.Code
	success int
}

func (c outages) Wordstat(ctx context.Context, l *budget.Ledger, m budget.Method, p []byte) ([]byte, *provider.Failure) {
	b, fail := c.metricsClient.Wordstat(ctx, l, m, p)
	if m != c.method || l.Usage().PaidCalls == c.success {
		return b, fail
	}
	if c.code == model.InvalidProviderData {
		return []byte("bad json"), nil
	}
	return nil, &provider.Failure{Code: c.code}
}

func TestBatchOutage(t *testing.T) {
	phrases := make([]string, 100)
	for i := range phrases {
		phrases[i] = fmt.Sprint("чай ", i)
	}
	for _, code := range []model.Code{model.ProviderTimeout, model.ProviderUnavailable, model.InvalidProviderData, model.ResponseLimit, model.RateLimited} {
		s := metricsFixture(t)
		s.Client = outages{metricsClient{t}, budget.Top, code, 0}
		m := s.KeywordMetrics(t.Context(), budget.New(nil, 100), MetricsInput{Phrases: phrases, Market: "RU", Window: "rolling_30d"})
		ideas := s.KeywordIdeas(t.Context(), budget.New(nil, 100), IdeasInput{Seeds: phrases, Market: "RU"})
		topics := TopicsService{MetricsService: s}.TopicCandidates(t.Context(), budget.New(nil, 100), TopicsInput{Seeds: phrases, Market: "RU"})
		for _, r := range []Result{m.Result, ideas.Result, topics.Result} {
			if r.Status != model.Error || r.Usage.Top != 3 || r.Issues[0].Code != code {
				t.Errorf("%s: %+v", code, r.Usage)
			}
		}
	}
}
func TestTopicHistoryOutage(t *testing.T) {
	s := metricsFixture(t)
	s.Client = outages{metricsClient{t}, budget.Dynamics, model.ProviderTimeout, 0}
	got := TopicsService{MetricsService: s}.TopicCandidates(t.Context(), budget.New(nil, 100), TopicsInput{Seeds: []string{"чай"}, Market: "RU", MaxDepth: 2})
	if got.Status != model.Partial || got.Usage.Dynamics != 3 || got.Usage.Top != 1 || got.Candidates[2].History != model.Failed || got.Candidates[3].History != model.Skipped {
		t.Fatal(got.Result)
	}
}

func TestBatchResetAndCachedResults(t *testing.T) {
	s := metricsFixture(t)
	s.Client = outages{metricsClient{t}, budget.Dynamics, model.ProviderUnavailable, 3}
	m := s.KeywordMetrics(t.Context(), budget.New(nil, 100), MetricsInput{Phrases: []string{"a", "A", "b", "c", "d", "e", "C", "f", "g"}, Market: "RU", Window: "history", From: "2026-11-01", To: "2026-11-30", Period: "month"})
	if m.Status != model.Partial || m.Usage.Dynamics != 6 || len(m.Rows) != 9 || len(m.Rows[3].Points) != 1 || m.Rows[8].Reason == nil || *m.Rows[8].Reason != model.ProviderUnavailable {
		t.Fatal(m.Result)
	}
}
func TestHistorySizeRespectsRawSpacingAndLongPrefixes(t *testing.T) {
	s := metricsFixture(t)
	for _, phrases := range [][]string{{"a b", "a  b", "a   b"}, {"a", "a", "b"}} {
		got := s.KeywordMetrics(t.Context(), budget.New(nil, 100), MetricsInput{Match: "raw", Phrases: phrases, Market: "RU", Window: "history", From: "2000-01-01", To: "2025-12-31", Period: "day"})
		if got.Status != model.Error || got.Usage.PaidCalls != 0 || got.Issues[0].Code != model.ResponseLimit {
			t.Error(phrases, got.Usage)
		}
	}
}

func TestHistorySizeBeforeSpending(t *testing.T) {
	s := metricsFixture(t)
	phrases := make([]string, 20)
	for i := range phrases {
		phrases[i] = fmt.Sprint("чай ", i)
	}
	m := s.KeywordMetrics(t.Context(), budget.New(nil, 100), MetricsInput{Phrases: phrases, Market: "RU", Window: "history", From: "2000-01-01", To: "2025-12-31", Period: "day"})
	if m.Status != model.Error || len(m.Issues) != 1 || m.Issues[0].Code != model.ResponseLimit || m.Usage.PaidCalls+m.Usage.Tree != 0 {
		t.Fatal(m.Status, m.Usage)
	}
}

type rateLimited struct {
	metricsClient
	reject int
}

func (c rateLimited) Wordstat(ctx context.Context, l *budget.Ledger, m budget.Method, p []byte) ([]byte, *provider.Failure) {
	b, fail := c.metricsClient.Wordstat(ctx, l, m, p)
	if m != budget.Tree && l.Usage().PaidCalls == c.reject {
		return nil, &provider.Failure{Code: model.RateLimited, Status: 429}
	}
	return b, fail
}

func TestRateLimitSkipsOnlyRejectedPhrase(t *testing.T) {
	s := metricsFixture(t)
	s.Client = rateLimited{metricsClient{t}, 3} // One top, then the second history.
	got := TopicsService{MetricsService: s}.TopicCandidates(t.Context(), budget.New(nil, 100), TopicsInput{Seeds: []string{"чай"}, Market: "RU"})
	var failed, ready int
	for _, row := range got.Candidates {
		switch row.History {
		case model.Failed:
			failed++
		case model.Skipped:
			t.Errorf("%s skipped", row.Phrase)
		default:
			ready++
		}
	}
	if failed != 1 || ready < 2 || got.Status != model.Partial || got.Usage.Dynamics != len(got.Candidates) || slices.Contains(got.StopReasons, string(model.RateLimited)) {
		t.Fatal(failed, ready, got.StopReasons, got.Usage)
	}
}
