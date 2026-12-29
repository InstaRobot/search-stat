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
