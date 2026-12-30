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
	Capacity                               func() int
	History                                func(*analysis.RankInput) (sent bool, stop model.Code)
}

type Result struct {
	OmittedSeeds            map[model.CandidateKey]string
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
	r := Result{OmittedSeeds: make(map[model.CandidateKey]string), ExpansionSkipped: make(map[string]model.Code)}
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
		var layer []analysis.RankInput
		r.Found = 0
		for _, c := range all.Items {
			if c.Count30D == nil {
				continue
			}
			r.Found++
			if c.Depth == 0 && !admitted[c.ID] {
				reason := string(model.CandidateLimit)
				if *c.Count30D < o.Rank.MinVolume {
					reason = "below_min_volume"
				}
				r.OmittedSeeds[c.Key] = reason
			}
			if !admitted[c.ID] && *c.Count30D >= o.Rank.MinVolume {
				layer = append(layer, analysis.RankInput{Candidate: c})
			}
		}
		slices.SortFunc(layer, analysis.CompareVolume)
		remaining := o.CandidateLimit - len(r.Rows)
		overflow := len(layer) > remaining
		if overflow {
			layer = layer[:remaining]
			r.stop(string(model.CandidateLimit))
		}
		for _, row := range layer {
			admitted[row.ID] = true
			delete(r.OmittedSeeds, row.Key)
		}
		halt = r.checkHistory(ctx, o, layer, halt)
		r.Rows = append(r.Rows, layer...)
		if ctx.Err() != nil && halt == "" {
			halt = model.Deadline
		}
		if halt != "" {
			r.stop(string(halt))
		}
		if depth >= o.MaxDepth {
			if !overflow && halt == "" {
				r.stop("max_depth")
			}
			return r
		}
		// A full layer is a limit only when a qualifying row or a
		// requested expansion would otherwise have been included.
		if halt == "" && len(r.Rows) == o.CandidateLimit {
			halt = model.CandidateLimit
		}
		queue = nil
		if halt == "" && o.Priority != "popular" {
			layer = order(layer, o.Rank, o.Priority)
		}
		for _, row := range layer {
			if visited[row.ID] {
				continue
			}
			if halt != "" {
				r.ExpansionSkipped[row.ID] = halt
				r.stop(string(halt))
			} else {
				queue = append(queue, row.Candidate)
			}
		}
		if halt != "" && (halt != model.CandidateLimit || overflow || len(r.ExpansionSkipped) > 0) {
			return r
		}
	}
	r.stop("queue_empty")
	return r
}

// For a limited sample, cover the full range of volumes. Keep the response
// order unchanged and try unused rows if validation costs no history slot.
func historyOrder(size, capacity int) []int {
	order := make([]int, 0, size)
	sampled := make([]bool, size)
	if capacity >= 2 && capacity < size {
		for i := range capacity {
			index := i * (size - 1) / (capacity - 1)
			order = append(order, index)
			sampled[index] = true
		}
	}
	for i := range size {
		if !sampled[i] {
			order = append(order, i)
		}
	}
	return order
}

func (r *Result) checkHistory(ctx context.Context, o Options, layer []analysis.RankInput, halt model.Code) model.Code {
	needsHistory := slices.ContainsFunc(o.Rankings, func(name string) bool {
		return name != "popular" && (name != "overall" || o.Rank.VolumeWeight != 1)
	})
	available := o.HistoryLimit - r.HistoryAttempted
	if o.Capacity != nil {
		available = min(available, o.Capacity())
	}
	for _, i := range historyOrder(len(layer), available) {
		row := &layer[i]

		if ctx.Err() != nil && halt == "" {
			halt = model.Deadline
		}
		switch {
		case !needsHistory:
			row.History = model.Skipped
		case halt != "":
			row.History = model.Skipped
			row.HistoryReason = halt
		case r.HistoryAttempted >= o.HistoryLimit:
			row.History = model.Skipped
			row.HistoryReason = model.HistoryLimit
			r.stop(string(model.HistoryLimit))
		default:
			var sent bool
			sent, halt = o.History(row)
			if sent {
				r.HistoryAttempted++
			} else if halt != "" {
				row.History, row.HistoryReason = model.Skipped, halt
			}
		}
	}
	return halt
}

// Expand ranked candidates first, then the remaining ones in volume order.
func order(rows []analysis.RankInput, opts analysis.RankOptions, priority string) []analysis.RankInput {
	ranks, _ := analysis.Rank(rows, opts)
	byID := make(map[string]analysis.RankInput, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	ordered := make([]analysis.RankInput, 0, len(rows))
	for _, list := range [][]string{ranks[priority], ranks["popular"]} {
		for _, id := range list {
			if row, ok := byID[id]; ok {
				ordered = append(ordered, row)
				delete(byID, id)
			}
		}
	}
	return ordered
}
