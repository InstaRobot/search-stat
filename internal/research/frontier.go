package research

import (
	"context"
	"slices"

	"github.com/InstaRobot/search-stat/internal/analysis"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/wordstat"
)

type Options struct {
	Scope                                  model.Scope
	MaxDepth, CandidateLimit, HistoryLimit int
	Rankings                               []string
	Priority                               string
	Rank                                   analysis.RankOptions
	Top                                    func(string) (*wordstat.Top, model.Code)
	History                                func(*analysis.RankInput) model.Code
}

type Result struct {
	Rows                    []analysis.RankInput
	Found, HistoryAttempted int
	Stops                   []string
	ExpansionSkipped        map[string]model.Code
}

func (r *Result) stop(reason string) {
	if !slices.Contains(r.Stops, reason) {
		r.Stops = append(r.Stops, reason)
	}
}

// Walk uses validated limits. Callbacks share the caller's context and ledger.
// Return a code to halt all further work, or record recoverable failures in
// the caller and return an empty code. History fills the row's analysis.
func Walk(ctx context.Context, seeds []string, o Options) Result {
	r := Result{ExpansionSkipped: make(map[string]model.Code)}
	o.Rank.ResultLimit = 0
	var all model.Candidates
	for _, p := range seeds {
		all.Add(o.Scope, p, 0, model.Origin{Kind: model.Seed})
	}
	queue := slices.Clone(all.Items)
	visited := make(map[string]bool)
	admitted := make(map[string]bool)
	var halt model.Code
	for depth := 1; len(queue) > 0; depth++ {
		for _, c := range queue {
			if ctx.Err() != nil && halt == "" {
				halt = model.Deadline
			}
			if halt == "" {
				top, code := o.Top(c.Phrase)
				halt = code
				if top != nil {
					top.AddIdeas(&all, o.Scope, depth)
				}
			}
			if halt != "" {
				r.ExpansionSkipped[c.ID] = halt
				continue
			}
			visited[c.ID] = true
		}

		// Merge all observations in the layer before applying the candidate cap.
		var fresh []analysis.RankInput
		r.Found = 0
		for _, c := range all.Items {
			if c.Count30D == nil {
				continue
			}
			r.Found++
			if !admitted[c.ID] {
				fresh = append(fresh, analysis.RankInput{Candidate: c})
			}
		}
		layer := order(fresh, o.Rank, "popular")
		layer = layer[:min(len(layer), o.CandidateLimit-len(r.Rows))]
		for _, row := range layer {
			admitted[row.ID] = true
		}
		halt = r.checkHistory(ctx, o, layer, halt)
		r.Rows = append(r.Rows, layer...)
		if ctx.Err() != nil && halt == "" {
			halt = model.Deadline
		}
		if halt == "" && len(r.Rows) == o.CandidateLimit {
			halt = model.CandidateLimit
		}
		if halt != "" {
			r.stop(string(halt))
			for _, row := range layer {
				if !visited[row.ID] {
					r.ExpansionSkipped[row.ID] = halt
				}
			}
			return r
		}
		if depth >= o.MaxDepth {
			r.stop("max_depth")
			return r
		}
		queue = nil
		if o.Priority != "popular" {
			layer = order(layer, o.Rank, o.Priority)
		}
		for _, row := range layer {
			if !visited[row.ID] {
				queue = append(queue, row.Candidate)
			}
		}
	}
	r.stop("queue_empty")
	return r
}

func (r *Result) checkHistory(ctx context.Context, o Options, layer []analysis.RankInput, halt model.Code) model.Code {
	for i := range layer {
		row := &layer[i]

		if ctx.Err() != nil && halt == "" {
			halt = model.Deadline
		}
		switch {
		case len(o.Rankings) == 1 && o.Priority == "popular":
			row.History = model.Skipped
		case halt != "":
			row.History = model.Skipped
			row.HistoryReason = halt
		case r.HistoryAttempted >= o.HistoryLimit:
			row.History = model.Skipped
			row.HistoryReason = model.HistoryLimit
			r.stop(string(model.HistoryLimit))
		default:
			halt = o.History(row)
			if halt == model.CallLimit || halt == model.BudgetExhausted {
				row.History = model.Skipped
				row.HistoryReason = halt
			} else {
				r.HistoryAttempted++
			}
		}
	}
	return halt
}

// Append unranked candidates in volume order. The popular list also
// excludes rows below the volume threshold.
func order(rows []analysis.RankInput, opts analysis.RankOptions, priority string) []analysis.RankInput {
	ranks, _ := analysis.Rank(rows, opts)
	byID := make(map[string]analysis.RankInput, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	var ordered []analysis.RankInput
	lists := [][]string{ranks[priority]}
	if priority != "popular" {
		lists = append(lists, ranks["popular"])
	}
	for _, list := range lists {
		for _, id := range list {
			if row, ok := byID[id]; ok {
				ordered = append(ordered, row)
				delete(byID, id)
			}
		}
	}
	return ordered
}
