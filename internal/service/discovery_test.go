package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

func TestFreeCapabilities(t *testing.T) {
	s, _, _ := topicFixture(t)
	got := s.SearchCapabilities(t.Context(), budget.New(nil, 2), CapabilitiesInput{Market: "RU"})
	if got.Status != model.OK || got.Usage.Tree != 1 || got.Usage.RSS != 1 || got.Usage.PaidCalls != 0 || len(got.Capabilities) != 2 {
		t.Fatal(got)
	}
	w, r := got.Capabilities[0], got.Capabilities[1]
	if !w.Configured || !*w.MarketSupported || w.DataConfirmed != nil || w.Evidence != "tree" || len(w.Metrics) != 4 || !*r.DataConfirmed || r.Evidence != "rss" || len(r.Devices) != 0 {
		t.Fatal(w, r)
	}
	m := s.KeywordMetrics(t.Context(), budget.New(nil, 2), MetricsInput{Market: "RU", Source: model.GoogleTrendsRSS, Window: "rolling_30d", Phrases: []string{"чай"}})
	if m.Status != model.Error || m.Issues[0].Code != model.UnsupportedMetric || m.Usage.PaidCalls != 0 || m.Usage.Tree != 0 {
		t.Fatal(m)
	}
}

type emptyRSS struct{}

func (emptyRSS) RSS(context.Context, *budget.Ledger, string) ([]byte, *provider.Failure) {
	return []byte(`<rss version="2.0"><channel><link>https://trends.google.com/trending/rss?geo=RU</link></channel></rss>`), nil
}

func TestCapabilityEvidence(t *testing.T) {
	s, c, _ := topicFixture(t)
	check := func(sources ...model.Source) CapabilitiesResult {
		return s.SearchCapabilities(t.Context(), budget.New(nil, 2), CapabilitiesInput{Market: "RU", Sources: sources})
	}
	c.feedFail = true
	got := check()
	if got.Status != model.Partial || got.Capabilities[1].MarketSupported != nil || got.Capabilities[1].DataConfirmed != nil || !got.Issues[0].Retryable {
		t.Fatal(got)
	}
	s.RSS = emptyRSS{}
	got = check(model.GoogleTrendsRSS)
	if got.Status != model.OK || got.Usage.Tree != 0 || len(got.Capabilities) != 1 || *got.Capabilities[0].DataConfirmed || !*got.Capabilities[0].MarketSupported {
		t.Fatal(got)
	}
	delete(s.Config.Markets, "RU")
	got = check()
	if got.Status != model.Partial || *got.Capabilities[0].MarketSupported || !got.Capabilities[0].Configured {
		t.Fatal(got)
	}
	s.Config.Enabled = false
	got = check()
	if got.Capabilities[0].Configured || got.Capabilities[0].MarketSupported != nil {
		t.Fatal(got)
	}
	s.FeedConfig.Enabled = false
	if got = check(); got.Status != model.Error || got.Capabilities != nil || got.Issues[0].Code != model.NotConfigured {
		t.Fatal(got)
	}
	if got = check(model.Wordstat, model.Wordstat); got.Issues[0].Code != model.InvalidArgument {
		t.Fatal(got)
	}
}

func TestKeywordIdeas(t *testing.T) {
	s := metricsFixture(t)
	in := IdeasInput{Market: "RU", Seeds: []string{"чай", "кофе", "ЧАЙ"}}
	got := s.KeywordIdeas(t.Context(), budget.New(nil, 3), in)
	if got.Status != model.OK || got.Usage.PaidCalls != 2 || got.Usage.Tree != 1 || len(got.Items) != 4 || got.Items[0].Count30D != 81 || got.Items[3].Count30D != 0 || len(got.Associations) != 1 {
		t.Fatal(got)
	}
	a := got.Associations[0]
	if a.Count30D != 45 || len(a.Origins) != 2 || a.Origins[0].Kind != model.Associations || *a.Origins[1].Parent != "кофе" {
		t.Fatal(a)
	}
	got = s.KeywordIdeas(t.Context(), budget.New(nil, 1), in)
	if got.Status != model.Partial || *got.Issues[0].Index != 1 || len(got.Items) != 4 || len(got.Associations) != 1 {
		t.Fatal(got)
	}
	in.Seeds = append(in.Seeds, " ")
	if got = s.KeywordIdeas(t.Context(), budget.New(nil, 3), in); got.Status != model.Error || got.Usage.Tree != 0 {
		t.Fatal(got)
	}
}

type popularAssociations struct{ metricsClient }

func (c popularAssociations) Wordstat(_ context.Context, l *budget.Ledger, m budget.Method, p []byte) ([]byte, *provider.Failure) {
	r, _ := l.Reserve(m)
	r.Send()
	r.Settle(budget.Charged)
	if m == budget.Tree {
		return []byte(`{"regions":[{"id":"123","label":"Россия"}]}`), nil
	}
	var q struct{ Phrase string }
	if err := json.Unmarshal(p, &q); err != nil {
		c.t.Fatal(err)
	}
	return fmt.Appendf(nil, `{"results":[{"phrase":"%[1]s цена","count":"20"},{"phrase":"%[1]s купить","count":"10"},{"phrase":"общая","count":"5"}],
		"associations":[{"phrase":"около %[1]s","count":"9000"},{"phrase":"рядом с %[1]s","count":"8000"},{"phrase":"общая","count":"5"}]}`, q.Phrase), nil
}

// Associations are usually far more popular and used to fill the whole list.
func TestIdeasKeepRefinements(t *testing.T) {
	s := metricsFixture(t)
	s.Client = popularAssociations{metricsClient{t}}
	list := func(ideas []Idea) (phrases []string) {
		for _, idea := range ideas {
			phrases = append(phrases, idea.Phrase)
		}
		return phrases
	}
	in := IdeasInput{Market: "RU", Seeds: []string{"чай", "кофе"}, Limit: 2}
	got := s.KeywordIdeas(t.Context(), budget.New(nil, 2), in)
	if got.Status != model.OK || !slices.Equal(list(got.Items), []string{"кофе цена", "чай цена"}) || !slices.Equal(list(got.Associations), []string{"около кофе", "около чай"}) {
		t.Fatal(got.Status, list(got.Items), list(got.Associations))
	}
	in.Limit = 50
	got = s.KeywordIdeas(t.Context(), budget.New(nil, 2), in)
	if len(got.Items) != 5 || len(got.Associations) != 4 || got.Items[4].Phrase != "общая" || len(got.Items[4].Origins) != 4 {
		t.Fatal(list(got.Items), list(got.Associations))
	}
}

func TestIdeasLimitAfterMerge(t *testing.T) {
	s, _, _ := topicFixture(t)
	got := s.KeywordIdeas(t.Context(), budget.New(nil, 2), IdeasInput{Market: "RU", Seeds: []string{"чай", "кофе"}, Limit: 1})
	if got.Status != model.OK || len(got.Items) != 1 || got.Items[0].Phrase != "чай 20" || len(got.Items[0].Origins) != 2 {
		t.Fatal(got)
	}
}
