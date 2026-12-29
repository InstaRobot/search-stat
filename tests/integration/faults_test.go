package integration

import (
	"context"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/service"
)

func TestConcurrentAgents(t *testing.T) {
	rss, tree := newBarrier(2), newBarrier(4)
	defer rss.release()
	defer tree.release()
	f := fixture(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/trending/rss":
			rss.hold(r.Context())
		case "/v2/wordstat/getRegionsTree":
			tree.hold(r.Context())
		}
		return normal(r)
	})
	type result struct {
		term string
		out  service.TopicsResult
	}
	results := make(chan result, 4)
	for _, term := range []string{"чай", "кофе", "чай", "кофе"} {
		go func() {
			in := topics("основа")
			in.IncludeGoogleTrends = true
			in.TrendFilter.Language = "ru"
			in.TrendFilter.Include = []string{term}
			funds := int64(4)
			if term == "кофе" {
				funds = 6
			}
			results <- result{term, f.TopicCandidates(t.Context(), budget.New(&funds, 3), in)}
		}()
	}
	// Probe saturated slots through a separate client to verify process-wide limits.
	probe := fixture(t, normal)
	rss.wait(t)
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	l := budget.New(nil, 1)
	_, fail := probe.RSS.RSS(ctx, l, "RU")
	if fail == nil || fail.Code != model.Deadline || l.Usage().RSS != 0 {
		t.Fatal(fail, l.Usage())
	}
	rss.release()
	tree.wait(t)
	ctx2, stop := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer stop()
	l = budget.New(new(int64(2)), 1)
	_, fail = probe.Client.Wordstat(ctx2, l, budget.Top, []byte("{}"))
	if fail == nil || fail.Code != model.Deadline || l.Usage().PaidCalls != 0 || *l.Usage().RemainingKopecks != 2 {
		t.Fatal(fail, l.Usage())
	}
	reservation, code := l.Reserve(budget.Top)
	if code != "" || !reservation.Release() {
		t.Fatal("lost paid slot", code)
	}
	tree.release()
	for range 4 {
		r := <-results
		out := r.out
		want := []string{"основа", r.term + " один"}
		if r.term == "кофе" {
			want = append(want, "кофе два")
		}
		u := out.Usage
		if out.Status != model.OK || u.RSS != 1 || u.Tree != 1 || u.Top != len(want) || u.EstimatedKopecks != int64(2*len(want)) || *u.RemainingKopecks != 0 {
			t.Fatalf("%s: %+v %+v", r.term, out, out.TopicsData)
		}
		var got []string
		for _, row := range out.Candidates {
			got = append(got, row.Phrase)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) || out.Coverage.RSSSelected != len(want)-1 {
			t.Fatalf("%s: candidates %v, want %v, coverage %+v", r.term, got, want, out.Coverage)
		}
	}
}

func TestPartialDeadline(t *testing.T) {
	var sent, active atomic.Int32
	f := fixture(t, func(r *http.Request) (*http.Response, error) {
		active.Add(1)
		defer active.Add(-1)
		if sent.Add(1) == 3 { // Tree and first top request have completed.
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return normal(r)
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	out := f.TopicCandidates(ctx, budget.New(nil, 5), topics("чай", "кофе", "вода"))
	if ctx.Err() != context.DeadlineExceeded || out.Status != model.Partial || !slices.Contains(out.StopReasons, "deadline") ||
		len(out.Candidates) != 1 || out.Candidates[0].Phrase != "чай" || out.Usage.Top != 2 || !out.Usage.Uncertain || active.Load() != 0 {
		t.Fatalf("%+v %+v calls=%d active=%d", out, out.TopicsData, sent.Load(), active.Load())
	}
	// Advance the shared dispatcher past another full call before checking for late sends.
	next := fixture(t, normal).TopicCandidates(t.Context(), budget.New(nil, 1), topics("вода"))
	if next.Status != model.OK || sent.Load() != 3 || active.Load() != 0 {
		t.Fatalf("next=%v, prior calls=%d active=%d", next.Status, sent.Load(), active.Load())
	}
}

func TestDuplicateAndBudget(t *testing.T) {
	var sent atomic.Int32
	f := fixture(t, func(r *http.Request) (*http.Response, error) { sent.Add(1); return normal(r) })
	out := f.TopicCandidates(t.Context(), budget.New(new(int64(2)), 3), topics("чай", " ЧАЙ ", "кофе"))
	if out.Status != model.Partial || !slices.Contains(out.StopReasons, "budget_exhausted") || out.Usage.Top != 1 || sent.Load() != 2 || len(out.Candidates) != 1 || out.Candidates[0].Phrase != "чай" {
		t.Fatal(out, out.TopicsData)
	}
	in := topics("чай")
	in.Market = "RS"
	out = f.TopicCandidates(t.Context(), budget.New(nil, 1), in)
	if out.Status != model.Error || out.Issues[0].Code != model.UnsupportedMarket || sent.Load() != 2 {
		t.Fatal(out)
	}
}

func TestNetworkFailures(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   model.Code
		cost   int64
	}{
		{429, model.RateLimited, 2}, {500, model.ProviderUnavailable, 0}, {503, model.ProviderUnavailable, 2}, {302, model.ProviderUnavailable, 2}, {0, model.ProviderUnavailable, 2},
	} {
		var sent atomic.Int32
		f := fixture(t, func(r *http.Request) (*http.Response, error) {
			if sent.Add(1) == 1 {
				return normal(r)
			}
			if tc.status == 0 {
				return nil, http.ErrServerClosed
			}
			resp := response("")
			resp.StatusCode = tc.status
			resp.Header.Set("Location", "https://example.invalid/")
			return resp, nil
		})
		out := f.TopicCandidates(t.Context(), budget.New(nil, 4), topics("чай", "ЧАЙ"))
		if out.Status != model.Error || out.Issues[0].Code != tc.code || sent.Load() != 2 || out.Usage.Top != 1 || out.Usage.EstimatedKopecks != tc.cost || out.Usage.Uncertain != (tc.cost != 0) {
			t.Fatal(tc, out, sent.Load())
		}
	}
}

func TestHistory(t *testing.T) {
	for _, date := range []string{"2026-11-01", "2026-12-01"} {
		f := fixture(t, func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/v2/wordstat/dynamics" {
				return response(`{"results":[{"date":"` + date + `T00:00:00Z","count":"0"}]}`), nil
			}
			return normal(r)
		})
		out := f.KeywordMetrics(t.Context(), budget.New(nil, 1), service.MetricsInput{Market: "RU", Phrases: []string{"чай"}, Window: "history", Period: "month", From: "2026-10-01", To: "2026-11-30"})
		if date == "2026-12-01" {
			if out.Issues[0].Code != model.InvalidProviderData {
				t.Fatal(out)
			}
			continue
		}
		if out.Status != model.Partial || out.Issues[0].Code != model.MissingPeriod || out.Rows[0].Points[0].Count != nil || *out.Rows[0].Points[1].Count != 0 {
			t.Fatal(out)
		}
	}
}

func TestFeedFaults(t *testing.T) {
	for _, body := range []string{feed(""), "<rss>"} {
		f := fixture(t, func(*http.Request) (*http.Response, error) { return response(body), nil })
		out := f.SearchCapabilities(t.Context(), budget.New(nil, 1), service.CapabilitiesInput{Market: "RU", Sources: []model.Source{model.GoogleTrendsRSS}})
		if body == "<rss>" {
			if out.Status != model.Partial || out.Issues[0].Code != model.InvalidProviderData {
				t.Fatal(out)
			}
		} else if out.Status != model.OK || *out.Capabilities[0].DataConfirmed {
			t.Fatal(out)
		}
	}
}
