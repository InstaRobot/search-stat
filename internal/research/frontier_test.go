package research

import (
	"context"
	"slices"
	"testing"

	"github.com/InstaRobot/search-stat/internal/analysis"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/wordstat"
)

type graph map[string][]wordstat.TopRow

func options(g graph, calls *[]string) Options {
	return Options{MaxDepth: 2, CandidateLimit: 100, Priority: "popular", Rankings: []string{"popular"},
		Top: func(p string) (*wordstat.Top, model.Code) {
			*calls = append(*calls, p)
			return &wordstat.Top{Parent: p, Results: g[p]}, ""
		}}
}

func TestAssociationPriorityAcrossDepths(t *testing.T) {
	for _, limit := range []int{2, 3} {
		var calls []string
		o := options(graph{"A": {{Phrase: "B", Count: 10}}, "B": {{Phrase: "C", Count: 5}}}, &calls)
		o.IncludeAssociations = true
		o.CandidateLimit = limit
		o.HistoryLimit = 2
		o.Rankings = []string{"popular", "overall"}
		o.History = func(row *analysis.RankInput) (bool, model.Code) {
			calls = append(calls, "history "+row.Phrase)
			return true, ""
		}
		top := o.Top
		o.Top = func(p string) (*wordstat.Top, model.Code) {
			batch, code := top(p)
			batch.Associations = []wordstat.TopRow{{Phrase: "D", Count: 900}, {Phrase: "c", Count: 10}}
			return batch, code
		}
		got := Walk(t.Context(), []string{"A"}, o)
		if !slices.Equal(calls, []string{"A", "history B", "B", "history C"}) || got.Found != 3 || len(got.Rows) != limit || got.DirectCount != 2 {
			t.Fatal(calls, got)
		}
		c := got.Rows[1]
		if c.Phrase != "C" || *c.Count30D != 5 || c.CountKind != model.Results || len(c.Origins) != 3 {
			t.Fatal(c.Candidate)
		}
		if limit == 2 && !slices.Contains(got.Stops, string(model.CandidateLimit)) || limit == 3 && (got.Rows[2].Phrase != "D" || got.Rows[2].HistoryReason != model.HistoryLimit) {
			t.Fatal(got)
		}
	}
}

func TestAssociationDuplicateAtExactLimit(t *testing.T) {
	o := Options{
		MaxDepth: 2, CandidateLimit: 1, IncludeAssociations: true,
		Rankings: []string{"popular"}, Priority: "popular",
		Top: func(p string) (*wordstat.Top, model.Code) {
			rows := []wordstat.TopRow{{Phrase: p, Count: 8}}
			return &wordstat.Top{Parent: p, Results: rows, Associations: rows}, ""
		},
	}
	got := Walk(t.Context(), []string{"A"}, o)
	if got.Found != 1 || len(got.Rows) != 1 || !slices.Equal(got.Stops, []string{"queue_empty"}) {
		t.Fatal(got)
	}
}

func TestDepthCycle(t *testing.T) {
	g := graph{"A": {{Phrase: "B", Count: 10}}, "B": {{Phrase: "a", Count: 5}, {Phrase: "C", Count: 9}}}
	for depth := 1; depth <= 3; depth++ {
		var calls []string
		o := options(g, &calls)
		o.MaxDepth = depth
		got := Walk(t.Context(), []string{" A ", "a"}, o)
		if !slices.Equal(calls, []string{"A", "B", "C"}[:depth]) {
			t.Fatalf("depth %d calls %v", depth, calls)
		}
		if depth == 1 {
			if got.Found != 1 || !slices.Contains(got.Stops, "max_depth") {
				t.Fatal(got)
			}
		} else if got.Found != 3 || got.Rows[1].Phrase != "C" || got.Rows[2].Depth != 0 || len(got.Rows[2].Origins) != 2 {
			t.Fatal(got)
		}
	}
}

func TestLastCallPriority(t *testing.T) {
	var calls, history []string
	o := options(graph{"A": {{Phrase: "B", Count: 100}, {Phrase: "C", Count: 5}, {Phrase: "D", Count: 10}}}, &calls)
	top := o.Top
	o.Top = func(p string) (*wordstat.Top, model.Code) {
		if len(calls) == 2 {
			return nil, model.CallLimit
		}
		return top(p)
	}
	o.Priority = "overall"
	o.Rankings = []string{"overall", "popular"}
	o.Rank.ResultLimit = 1
	o.HistoryLimit = 3
	o.History = func(r *analysis.RankInput) (bool, model.Code) {
		history = append(history, r.Phrase)
		if r.Phrase == "C" {
			v := 80.
			r.ChangePct = &v
		}
		return true, ""
	}
	got := Walk(t.Context(), []string{"A"}, o)
	if !slices.Equal(history, []string{"B", "D", "C"}) || !slices.Equal(calls, []string{"A", "C"}) || !slices.Contains(got.Stops, "call_limit") || len(got.Rows) != 3 || got.ExpansionSkipped[got.Rows[0].ID] != model.CallLimit || got.ExpansionSkipped[got.Rows[1].ID] != model.CallLimit {
		t.Fatal(history, calls, got)
	}
}

func TestLayerLimitAndHistory(t *testing.T) {
	var calls, history []string
	o := options(graph{"first seed": {{Phrase: "z", Count: 7}, {Phrase: "x", Count: 1}}, "second": {{Phrase: "a", Count: 7}, {Phrase: "X", Count: 8}, {Phrase: "low", Count: 0}}}, &calls)
	o.CandidateLimit = 2
	o.Rank.MinVolume = 1
	o.Rankings = []string{"popular", "overall"}
	o.HistoryLimit = 1
	o.History = func(r *analysis.RankInput) (bool, model.Code) { history = append(history, r.Phrase); return true, "" }
	got := Walk(t.Context(), []string{"first  seed", " FIRST seed", "second"}, o)
	if !slices.Equal(calls, []string{"first seed", "second"}) || got.Found != 4 || len(got.Rows) != 2 || got.Rows[1].Phrase != "a" || len(got.Rows[0].Origins) != 2 || !slices.Equal(history, []string{"x"}) || !slices.Contains(got.Stops, "candidate_limit") || got.Rows[1].HistoryReason != model.HistoryLimit {
		t.Fatal(calls, history, got)
	}
}

func TestFallbackAndHistoryBudget(t *testing.T) {
	for _, limit := range []int{0, 1, 5} {
		var calls []string
		o := options(graph{"a": {{Phrase: "c", Count: 4}, {Phrase: "b", Count: 4}}, "b": {{Phrase: "d", Count: 9}, {Phrase: "C", Count: 4}}}, &calls)
		o.HistoryLimit = limit
		if limit < 5 {
			o.Priority = "overall"
			o.Rankings = []string{"overall"}
		}
		o.Rank.ResultLimit = 1
		o.History = func(r *analysis.RankInput) (bool, model.Code) {
			calls = append(calls, "history "+r.Phrase)
			return true, ""
		}
		got := Walk(t.Context(), []string{"a"}, o)
		want := []string{"a", "b", "c"}
		if limit == 1 {
			want = []string{"a", "history b", "b", "c"}
		}
		if !slices.Equal(calls, want) || len(got.Rows) != 3 || got.HistoryAttempted != len(want)-3 {
			t.Fatal(calls, got)
		}
	}
}

func TestEmptyAndCancelled(t *testing.T) {
	var calls []string
	o := options(nil, &calls)
	if got := Walk(t.Context(), nil, o); len(calls) != 0 || !slices.Contains(got.Stops, "queue_empty") {
		t.Fatal(got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := Walk(ctx, []string{"a"}, o); len(calls) != 0 || !slices.Contains(got.Stops, "deadline") {
		t.Fatal(got)
	}
}

func TestHistoryBudgetStopsExpansion(t *testing.T) {
	var calls []string
	o := options(graph{"a": {{Phrase: "b", Count: 4}, {Phrase: "c", Count: 2}}}, &calls)
	o.Priority = "overall"
	o.Rankings = []string{"overall"}
	o.HistoryLimit = 2
	o.History = func(r *analysis.RankInput) (bool, model.Code) {
		calls = append(calls, r.Phrase)
		return false, model.BudgetExhausted
	}
	got := Walk(t.Context(), []string{"a"}, o)
	if !slices.Equal(calls, []string{"a", "b"}) || got.HistoryAttempted != 0 || len(got.ExpansionSkipped) != 2 || !slices.Contains(got.Stops, "budget_exhausted") {
		t.Fatal(calls, got)
	}
	for _, row := range got.Rows {
		if row.HistoryReason != model.BudgetExhausted || row.History != model.Skipped {
			t.Fatal(row)
		}
	}
}

func TestAssociationsRespectMandatoryStop(t *testing.T) {
	var calls []string
	o := options(graph{"чай": {{Phrase: "чай", Count: 40}, {Phrase: "чай зелёный", Count: 20}}}, &calls)
	o.IncludeAssociations, o.MaxDepth, o.HistoryLimit = true, 1, 10
	o.Rankings = []string{"growing"}
	top := o.Top
	o.Top = func(p string) (*wordstat.Top, model.Code) {
		batch, code := top(p)
		batch.Associations = []wordstat.TopRow{{Phrase: "кофе", Count: 900}}
		return batch, code
	}
	o.History = func(row *analysis.RankInput) (bool, model.Code) {
		calls = append(calls, "history "+row.Phrase)
		if row.Phrase == "чай зелёный" {
			return true, model.ProviderDenied
		}
		return true, ""
	}
	got := Walk(t.Context(), []string{"чай"}, o)
	if !slices.Equal(calls, []string{"чай", "history чай", "history чай зелёный"}) || len(got.Rows) != 3 || got.Rows[2].HistoryReason != model.ProviderDenied {
		t.Fatal(calls, got)
	}
}

func TestDeepAssociationDepth(t *testing.T) {
	var calls []string
	o := options(graph{"A": {{Phrase: "B", Count: 10}}, "B": {{Phrase: "C", Count: 5}}}, &calls)
	o.IncludeAssociations = true
	top := o.Top
	o.Top = func(p string) (*wordstat.Top, model.Code) {
		batch, code := top(p)
		if p == "B" {
			batch.Associations = []wordstat.TopRow{{Phrase: "D", Count: 900}}
		}
		return batch, code
	}
	got := Walk(t.Context(), []string{"A"}, o)
	if last := got.Rows[len(got.Rows)-1]; last.Phrase != "D" || last.Depth != 2 {
		t.Fatal(last.Phrase, last.Depth)
	}
}

func trendOptions(calls *[]string) Options {
	o := options(graph{
		"seed":  {{Phrase: "seed a", Count: 30}, {Phrase: "seed b", Count: 20}},
		"trend": {{Phrase: "trend a", Count: 9000}, {Phrase: "trend b", Count: 8000}, {Phrase: "seed b", Count: 20}},
	}, calls)
	o.MaxDepth, o.HistoryLimit = 1, 10
	o.Rankings = []string{"growing"}
	o.Trends = []string{"trend"}
	o.History = func(row *analysis.RankInput) (bool, model.Code) {
		*calls = append(*calls, "history "+row.Phrase)
		return true, ""
	}
	return o
}

func phrases(rows []analysis.RankInput) (list []string) {
	for _, row := range rows {
		list = append(list, row.Phrase)
	}
	return list
}

// A headline often has far more popular phrases than the author's seed.
func TestTrendsUseRemainingHistories(t *testing.T) {
	var calls []string
	o := trendOptions(&calls)
	o.HistoryLimit = 3
	got := Walk(t.Context(), []string{"seed"}, o)
	if !slices.Equal(calls, []string{"seed", "history seed a", "history seed b", "trend", "history trend a"}) ||
		!slices.Equal(phrases(got.Rows), []string{"seed a", "seed b", "trend a", "trend b"}) ||
		got.DirectCount != 2 || got.TrendCount != 2 || got.Found != 4 || got.Rows[3].HistoryReason != model.HistoryLimit {
		t.Fatal(calls, phrases(got.Rows), got)
	}
}

func TestTrendsUseRemainingCandidates(t *testing.T) {
	for _, limit := range []int{2, 3} {
		var calls []string
		o := trendOptions(&calls)
		o.CandidateLimit = limit
		got := Walk(t.Context(), []string{"seed"}, o)
		if got.DirectCount != 2 || got.TrendCount != limit-2 || !slices.Contains(got.Stops, string(model.CandidateLimit)) {
			t.Error(limit, phrases(got.Rows), got.Stops)
		}
		// Without a free place even the headline's own lookup is a waste.
		if slices.Contains(calls, "trend") != (limit == 3) {
			t.Error(limit, calls)
		}
	}
}

func TestTrendsSkippedAfterStop(t *testing.T) {
	var calls []string
	o := trendOptions(&calls)
	o.History = func(row *analysis.RankInput) (bool, model.Code) {
		calls = append(calls, "history "+row.Phrase)
		return false, model.BudgetExhausted
	}
	got := Walk(t.Context(), []string{"seed"}, o)
	if !slices.Equal(calls, []string{"seed", "history seed a"}) || got.TrendCount != 0 || !slices.Contains(got.Stops, string(model.BudgetExhausted)) {
		t.Fatal(calls, got)
	}
}

func TestTrendsPrecedeAssociations(t *testing.T) {
	var calls []string
	o := trendOptions(&calls)
	o.IncludeAssociations = true
	o.HistoryLimit = 5
	top := o.Top
	o.Top = func(p string) (*wordstat.Top, model.Code) {
		batch, code := top(p)
		// An association of the seed that the headline returns directly.
		batch.Associations = []wordstat.TopRow{{Phrase: "related " + p, Count: 99999}, {Phrase: "trend b", Count: 8000}}
		return batch, code
	}
	got := Walk(t.Context(), []string{"seed"}, o)
	if !slices.Equal(phrases(got.Rows), []string{"seed a", "seed b", "trend a", "trend b", "related seed", "related trend"}) ||
		got.DirectCount != 2 || got.TrendCount != 2 || got.Rows[4].History == model.Skipped || got.Rows[5].HistoryReason != model.HistoryLimit {
		t.Fatal(calls, phrases(got.Rows), got)
	}
}

// Headlines go one level deeper on their own remainder, like the seeds.
func TestTrendExpansionFollowsSeedExpansion(t *testing.T) {
	var calls []string
	o := trendOptions(&calls)
	o.MaxDepth, o.Rankings, o.CandidateLimit = 2, []string{"popular"}, 5
	Walk(t.Context(), []string{"seed"}, o)
	if !slices.Equal(calls, []string{"seed", "seed a", "seed b", "trend", "trend a", "trend b"}) {
		t.Fatal(calls)
	}
}
