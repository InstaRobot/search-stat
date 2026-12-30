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
	IncludeAssociations                    bool
	Rankings                               []string
	Priority                               string
	Rank                                   analysis.RankOptions
	Top                                    func(string) (*wordstat.Top, model.Code)
	History                                func(*analysis.RankInput) (sent bool, stop model.Code)
}

type Result struct {
	OmittedSeeds            map[model.CandidateKey]string
	Rows                    []analysis.RankInput
	Found, HistoryAttempted int
	DirectCount             int // Rows[:DirectCount] contains only direct results.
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
	// Defer associations until every direct layer has had first use of
	// the budget. A later result may also match an earlier association.
	type batch struct {
		top   *wordstat.Top
		depth int
	}
	var pending []batch
	queue := slices.Clone(all.Items)
	visited := make(map[string]bool)
	admitted := make(map[string]bool)
	var halt model.Code
	for depth := 1; ; depth++ {
		if len(queue) == 0 {
			r.stop("queue_empty")
			break
		}
		for _, c := range queue {
			if ctx.Err() != nil && halt == "" {
				halt = model.Deadline
			}
			if halt == "" {
				top, code := o.Top(c.Phrase)
				halt = code
				if top != nil {
					top.AddResults(&all, o.Scope, depth)
					if o.IncludeAssociations && len(top.Associations) > 0 {
						pending = append(pending, batch{top, depth})
					}
				}
			}
			if halt != "" {
				r.ExpansionSkipped[c.ID] = halt
				continue
			}
			visited[c.ID] = true
		}

		r.Found = 0
		layer, overflow := r.admitLayer(all.Items, model.Results, admitted, o)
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
			break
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
			break
		}
	}
	r.DirectCount = len(r.Rows)
	if len(pending) == 0 {
		return r
	}
	for _, b := range pending {
		b.top.AddAssociations(&all, o.Scope, b.depth)
	}
	related, _ := r.admitLayer(all.Items, model.Associations, admitted, o)
	if len(related) == 0 {
		return r
	}
	if stop := r.checkHistory(ctx, o, related, halt); stop != "" {
		r.stop(string(stop))
	}
	r.Rows = append(r.Rows, related...)
	return r
}

// Merge observations before applying the cap. CountKind favors direct
// results so a phrase found in both groups is considered only once.
func (r *Result) admitLayer(candidates []*model.Candidate, kind model.OriginKind, admitted map[string]bool, o Options) ([]analysis.RankInput, bool) {
	var layer []analysis.RankInput

	for _, c := range candidates {
		if c.CountKind != kind || c.Count30D == nil {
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
		r.stop(string(model.CandidateLimit))
		layer = layer[:remaining]
	}
	for _, row := range layer {
		admitted[row.ID] = true
		delete(r.OmittedSeeds, row.Key)
	}
	return layer, overflow
}

func (r *Result) checkHistory(ctx context.Context, o Options, layer []analysis.RankInput, halt model.Code) model.Code {
	needsHistory := slices.ContainsFunc(o.Rankings, func(name string) bool {
		return name != "popular" && (name != "overall" || o.Rank.VolumeWeight != 1)
	})
	// The layer is in volume order. Rare phrases often have no monthly counts,
	// so a limited budget finds more growth among the largest ones.
	for i := range layer {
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
