package service

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/InstaRobot/search-stat/internal/analysis"
	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/research"
	"github.com/InstaRobot/search-stat/internal/trends"
	"github.com/InstaRobot/search-stat/internal/wordstat"
)

type TopicsService struct {
	MetricsService
	RSS        trends.Client
	FeedConfig config.GoogleTrendsRSS
}

type TopicsInput struct {
	SourceOptions struct {
		Wordstat struct {
			Device string `json:"device"`
		} `json:"yandex_wordstat"`
	} `json:"source_options"`
	MetricsSource  model.Source `json:"metrics_source"`
	Months         int          `json:"months"`
	Compare        string       `json:"compare"`
	VolumeWeight   *float64     `json:"volume_weight"`
	MinVolume      int64        `json:"min_volume"`
	MinGrowthPct   float64      `json:"min_growth_pct"`
	CandidateLimit int          `json:"candidate_limit"`
	ResultLimit    int          `json:"result_limit"`

	Market              string   `json:"market"`
	Seeds               []string `json:"seeds"`
	IncludeGoogleTrends bool     `json:"include_google_trends"`
	TrendFilter         struct {
		Language string   `json:"language"`
		Include  []string `json:"include"`
		Exclude  []string `json:"exclude"`
	} `json:"trend_filter"`
	Rankings        []string `json:"rankings"`
	RankingPriority string   `json:"ranking_priority"`
	MaxDepth        int      `json:"max_depth"`
	HistoryLimit    *int     `json:"history_limit"`
}

type Coverage struct {
	Found            int `json:"found"`
	Admitted         int `json:"admitted"`
	HistoryAttempted int `json:"history_attempted"`
	HistoryComplete  int `json:"history_complete"`
	Unverified       int `json:"unverified"`
	RSSSelected      int `json:"rss_selected"`
}

type Topic struct {
	analysis.Season
	ID       string           `json:"id"`
	Depth    int              `json:"depth"`
	Count30D *int64           `json:"count_30d"`
	Changes  analysis.Changes `json:"changes"`
	Score    *float64         `json:"score"`

	Phrase  string              `json:"phrase"`
	Origins []model.Origin      `json:"origins"`
	History model.HistoryStatus `json:"history"`
	Reasons []string            `json:"reasons"`
}

type TopicsData struct {
	Source       model.Source     `json:"source"`
	Device       string           `json:"device"`
	Periods      analysis.Windows `json:"periods"`
	Comparison   string           `json:"comparison"`
	VolumeWeight float64          `json:"volume_weight"`

	Coverage    Coverage            `json:"coverage"`
	Candidates  []Topic             `json:"candidates"`
	Rankings    map[string][]string `json:"rankings"`
	StopReasons []string            `json:"stop_reasons"`
}

type TopicsResult struct {
	Market      string `json:"market"`
	RetrievedAt string `json:"retrieved_at"`

	Status model.Status  `json:"status"`
	Issues []model.Issue `json:"issues"`
	Usage  budget.Usage  `json:"usage"`
	*TopicsData
}

func (in TopicsInput) options() (research.Options, *model.Issue) {
	if in.Rankings == nil {
		in.Rankings = []string{"overall", "popular", "growing", "seasonal"}
	}
	if in.RankingPriority == "" && len(in.Rankings) > 0 {
		in.RankingPriority = in.Rankings[0]
		if slices.Contains(in.Rankings, "overall") {
			in.RankingPriority = "overall"
		}
	}
	weight := 0.5
	if in.VolumeWeight != nil {
		weight = *in.VolumeWeight
	}
	history := 20
	if in.HistoryLimit != nil {
		history = *in.HistoryLimit
	}
	device := cmp.Or(in.SourceOptions.Wordstat.Device, "all")
	o := research.Options{
		Scope:    model.Scope{Market: in.Market, Device: device, Match: "broad", Period: "rolling_30d"},
		Rankings: in.Rankings, Priority: in.RankingPriority,
		MaxDepth: cmp.Or(in.MaxDepth, 2), CandidateLimit: cmp.Or(in.CandidateLimit, 100), HistoryLimit: history,
		Rank: analysis.RankOptions{
			MinVolume: in.MinVolume, MinGrowthPct: in.MinGrowthPct,
			Compare: cmp.Or(in.Compare, "previous"), VolumeWeight: weight, ResultLimit: cmp.Or(in.ResultLimit, 10),
		},
	}
	if !slices.Contains(o.Rankings, o.Priority) || history < 0 || o.MaxDepth < 1 ||
		o.CandidateLimit < 1 || o.Rank.ResultLimit < 1 || weight < 0 || weight > 1 ||
		in.MinVolume < 0 || in.MinGrowthPct < 0 || (o.Rank.Compare != "previous" && o.Rank.Compare != "year_ago") {
		return o, &model.Issue{Source: model.Service, Code: model.InvalidArgument, Message: "Invalid topic ranking or limit"}
	}
	for i, name := range in.Rankings {
		if !slices.Contains([]string{"popular", "overall", "seasonal", "growing"}, name) || slices.Contains(in.Rankings[:i], name) {
			return o, &model.Issue{Source: model.Service, Code: model.InvalidArgument, Message: "Invalid rankings"}
		}
	}
	_, issue := prepareMetrics(MetricsInput{Source: in.MetricsSource, Phrases: in.Seeds, Device: device, Match: "broad", Window: "rolling_30d"})
	return o, issue
}

type feedOrigins map[model.CandidateKey]model.Origin

func (s TopicsService) seeds(ctx context.Context, l *budget.Ledger, in TopicsInput, scope model.Scope, out *TopicsResult) ([]string, feedOrigins) {
	if !in.IncludeGoogleTrends {
		return in.Seeds, nil
	}
	items, fail := trends.NewCall(ctx, s.RSS, l, s.FeedConfig, in.Market).Feed()
	if fail != nil {
		issue := metricFailure(fail.Code, 0)
		issue.Source, issue.Index, issue.Message = model.GoogleTrendsRSS, nil, "Google Trends feed unavailable"
		out.Issues = append(out.Issues, issue)
		return in.Seeds, nil
	}
	f := trends.NewFilter(in.TrendFilter.Language, in.Seeds, in.TrendFilter.Include, in.TrendFilter.Exclude)
	if code := f.Warning(); code != "" {
		out.Issues = append(out.Issues, model.Issue{Source: model.Service, Code: code, Message: "Using literal matching for trends"})
	}
	seeds := slices.Clone(in.Seeds)
	origins := make(feedOrigins)
	for _, item := range items {
		term := f.Match(item.Title)
		key := scope.Key(item.Title)
		if _, seen := origins[key]; term == "" || seen {
			continue
		}
		seeds = append(seeds, item.Title)
		origins[key] = model.Origin{Kind: model.RSS, MatchedTerm: &term, ApproxTraffic: item.ApproxTraffic}
	}
	return seeds, origins
}

func topicStop(code model.Code) model.Code {
	switch code {
	case model.CallLimit, model.BudgetExhausted, model.Deadline:
		return code
	}
	return ""
}

func (s TopicsService) TopicCandidates(ctx context.Context, l *budget.Ledger, in TopicsInput) (out TopicsResult) {
	clock := s.Now
	if clock == nil {
		clock = time.Now
	}
	now := clock().UTC()
	out = TopicsResult{Market: in.Market, RetrievedAt: now.Format(time.RFC3339), Status: model.Error, Issues: []model.Issue{}}
	defer func() {
		out.Usage = l.Usage()
		if out.Usage.Uncertain {
			out.Issues = append(out.Issues, model.Issue{Code: model.CostUncertain, Source: model.Service, Message: "Final charge is unknown"})
		}
	}()
	o, issue := in.options()
	if issue != nil {
		out.Issues = append(out.Issues, *issue)
		return
	}
	windows, issue := analysis.NewWindows(now, cmp.Or(in.Months, 3))
	if issue != nil {
		out.Issues = append(out.Issues, *issue)
		return
	}
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(-2, 0, 0)
	span, issue := wordstat.NewHistoryRange("month", from.Format(time.DateOnly), windows.Recent.To, now)
	if issue != nil {
		out.Issues = append(out.Issues, *issue)
		return
	}
	if !s.Config.Enabled {
		out.Issues = append(out.Issues, model.Issue{Code: model.NotConfigured, Source: model.Wordstat, Message: "Wordstat is disabled"})
		return
	}

	seeds, rss := s.seeds(ctx, l, in, o.Scope, &out)
	indices := make(map[model.CandidateKey]int)
	for i, p := range in.Seeds {
		indices[o.Scope.Key(p)] = i
	}
	call := wordstat.NewCall(ctx, s.Client, l, s.Config, in.Market)
	checked := false
	o.Top = func(p string) (*wordstat.Top, model.Code) {
		top, fail := call.GetTop(p, "broad", o.Scope.Device, 50)
		if fail != nil {
			i, known := indices[o.Scope.Key(p)]
			issue := metricFailure(fail.Code, i)
			if !known {
				issue.Index = nil
			}
			out.Issues = append(out.Issues, issue)
			return nil, topicStop(fail.Code)
		}
		checked = true
		return top, ""
	}
	o.History = func(row *analysis.RankInput) model.Code {
		h, fail := call.GetDynamics(row.Phrase, "broad", o.Scope.Device, span)
		if fail != nil {
			row.History, row.HistoryReason = model.Failed, fail.Code
			return topicStop(fail.Code)
		}
		row.Changes = windows.Compare(h.Points)
		row.Season = windows.Season(h.Points)
		row.History = model.Ready
		if h.Reason != "" {
			row.History, row.HistoryReason = model.Incomplete, h.Reason
		}
		return ""
	}
	result := research.Walk(ctx, seeds, o)
	if !checked {
		if len(out.Issues) == 0 || ctx.Err() != nil {
			out.Issues = append(out.Issues, model.Issue{Source: model.Service, Code: model.Deadline, Message: "Topic search cancelled"})
		}
		return
	}
	out.finishTopics(result, o, windows, rss, indices)
	return
}

func (out *TopicsResult) finishTopics(result research.Result, o research.Options, windows analysis.Windows, rss feedOrigins, indices map[model.CandidateKey]int) {
	out.TopicsData = &TopicsData{
		Source: model.Wordstat, Device: o.Scope.Device, Periods: windows, Comparison: o.Rank.Compare, VolumeWeight: o.Rank.VolumeWeight,
		StopReasons: result.Stops, Candidates: make([]Topic, 0, len(result.Rows)),
		Coverage: Coverage{Found: result.Found, Admitted: len(result.Rows), HistoryAttempted: result.HistoryAttempted, RSSSelected: len(rss)},
	}
	ranks, details := analysis.Rank(result.Rows, o.Rank)
	out.Rankings = make(map[string][]string)
	for _, name := range o.Rankings {
		out.Rankings[name] = ranks[name]
	}
	for _, row := range result.Rows {
		origins := row.Origins
		if origin, ok := rss[row.Key]; ok {
			if _, userSeed := indices[row.Key]; !userSeed {
				origins = slices.DeleteFunc(origins, func(o model.Origin) bool { return o.Kind == model.Seed })
			}
			origins = append(origins, origin)
		}
		d := details[row.ID]
		if row.History == model.Ready {
			out.Coverage.HistoryComplete++
		}
		for _, code := range []model.Code{row.HistoryReason, row.CountReason} {
			if code == "" || row.History == model.Skipped && code == row.HistoryReason {
				continue
			}
			i, known := indices[row.Key]
			issue := metricFailure(code, i)
			if !known {
				issue.Index = nil
			}
			issue.Message = "Incomplete Wordstat data for " + row.ID
			out.Issues = append(out.Issues, issue)
		}
		if code := result.ExpansionSkipped[row.ID]; code != "" {
			d.Reasons = append(d.Reasons, "expansion_skipped")
			if !slices.Contains(d.Reasons, string(code)) {
				d.Reasons = append(d.Reasons, string(code))
			}

		}
		out.Candidates = append(out.Candidates, Topic{
			ID: row.ID, Phrase: row.Phrase, Depth: row.Depth, Origins: origins, Count30D: row.Count30D,
			Changes: row.Changes, Season: row.Season, History: row.History, Score: d.Score, Reasons: d.Reasons,
		})
	}
	out.Coverage.Unverified = len(result.Rows) - out.Coverage.HistoryComplete
	for _, stop := range result.Stops {
		code := model.Code(stop)
		switch code {
		case model.CandidateLimit:
			if result.Found == len(result.Rows) && len(result.ExpansionSkipped) == 0 {
				continue
			}
		case model.HistoryLimit, model.CallLimit, model.BudgetExhausted, model.Deadline:
		default:
			continue
		}
		if !slices.ContainsFunc(out.Issues, func(i model.Issue) bool { return i.Code == code }) {
			out.Issues = append(out.Issues, model.Issue{Source: model.Service, Code: code, Message: "Topic search stopped by service limit"})
		}
	}
	out.Status = model.OK
	for _, issue := range out.Issues {
		if issue.Code != model.LiteralOnly {
			out.Status = model.Partial
			break
		}
	}
}
