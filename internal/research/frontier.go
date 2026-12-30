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
	Trends                                 []string // Headlines looked up after the seeds.
	Priority                               string
	Rank                                   analysis.RankOptions
	Top                                    func(string) (*wordstat.Top, model.Code)
	History                                func(*analysis.RankInput) (sent bool, stop model.Code)
}

type Result struct {
	OmittedSeeds            map[model.CandidateKey]string
	Rows                    []analysis.RankInput
	Found, HistoryAttempted int
	// Rows holds direct results of the seeds, then of the trends, then
	// phrases known only as associations.
	DirectCount, TrendCount int
	Stops                   []string
	ExpansionSkipped        map[string]model.Code
}

func (r *Result) stop(reason string) {
	if !slices.Contains(r.Stops, reason) {
		r.Stops = append(r.Stops, reason)
	}
}

type batch struct {
	top   *wordstat.Top
	depth int
}

// walker carries the state shared by successive groups of one search.
type walker struct {
	Options
	*Result
	all               model.Candidates
	visited, admitted map[string]bool
	pending           []batch // Results whose associations are still unused.
	halt              model.Code
}

// Walk uses validated limits. Callbacks share the caller's context and ledger.
// Return a code to halt all further work, or record recoverable failures in
// the caller and return an empty code. History fills the row's analysis.
//
// The author's seeds use the budget first. Trends get what is left, since one
// shared word can bring in far more popular phrases about something else.
func Walk(ctx context.Context, seeds []string, o Options) Result {
	r := Result{OmittedSeeds: make(map[model.CandidateKey]string), ExpansionSkipped: make(map[string]model.Code)}
	o.Rank.ResultLimit = 0
	w := walker{Options: o, Result: &r, visited: make(map[string]bool), admitted: make(map[string]bool)}
	w.expand(ctx, seeds)
	r.DirectCount = len(r.Rows)
	if len(o.Trends) > 0 {
		if w.halt == "" && len(r.Rows) == o.CandidateLimit {
			w.halt = model.CandidateLimit
		}
		w.expand(ctx, o.Trends)
		r.TrendCount = len(r.Rows) - r.DirectCount
	}

	// Defer associations until every direct layer has had first use of
	// the budget. A later result may also match an earlier association.
	for _, b := range w.pending {
		b.top.AddAssociations(&w.all, o.Scope, b.depth)
	}
	related, _ := r.admitLayer(w.all.Items, model.Associations, w.admitted, o)
	if len(related) == 0 {
		return r
	}
	if stop := r.checkHistory(ctx, o, related, w.halt); stop != "" {
		r.stop(string(stop))
	}
	r.Rows = append(r.Rows, related...)
	return r
}

// expand looks up one group of phrases with its direct results, level by level.
func (w *walker) expand(ctx context.Context, group []string) {
	var queue []*model.Candidate
	for _, p := range group {
		c := w.all.Add(w.Scope, p, 0, model.Origin{Kind: model.Seed})
		if !w.visited[c.ID] && !slices.Contains(queue, c) {
			queue = append(queue, c)
		}
	}
	for depth := 1; ; depth++ {
		if len(queue) == 0 {
			w.stop("queue_empty")
			break
		}
		for _, c := range queue {
			if ctx.Err() != nil && w.halt == "" {
				w.halt = model.Deadline
			}
			if w.halt == "" {
				top, code := w.Top(c.Phrase)
				w.halt = code
				if top != nil {
					top.AddResults(&w.all, w.Scope, depth)
					if w.IncludeAssociations && len(top.Associations) > 0 {
						w.pending = append(w.pending, batch{top, depth})
					}
				}
			}
			if w.halt != "" {
				w.ExpansionSkipped[c.ID] = w.halt
				continue
			}
			w.visited[c.ID] = true
		}

		w.Found = 0
		layer, overflow := w.admitLayer(w.all.Items, model.Results, w.admitted, w.Options)
		w.halt = w.checkHistory(ctx, w.Options, layer, w.halt)
		w.Rows = append(w.Rows, layer...)
		if ctx.Err() != nil && w.halt == "" {
			w.halt = model.Deadline
		}
		if w.halt != "" {
			w.stop(string(w.halt))
		}
		if depth >= w.MaxDepth {
			if !overflow && w.halt == "" {
				w.stop("max_depth")
			}
			break
		}
		// A full layer is a limit only when a qualifying row or a
		// requested expansion would otherwise have been included.
		if w.halt == "" && len(w.Rows) == w.CandidateLimit {
			w.halt = model.CandidateLimit
		}
		queue = nil
		if w.halt == "" && w.Priority != "popular" {
			layer = order(layer, w.Rank, w.Priority)
		}
		for _, row := range layer {
			if w.visited[row.ID] {
				continue
			}
			if w.halt != "" {
				w.ExpansionSkipped[row.ID] = w.halt
				w.stop(string(w.halt))
			} else {
				queue = append(queue, row.Candidate)
			}
		}
		if w.halt != "" && (w.halt != model.CandidateLimit || overflow || len(w.ExpansionSkipped) > 0) {
			break
		}
	}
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
