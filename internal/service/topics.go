package service

import (
	"cmp"
	"context"
	"maps"
	"math"
	"slices"
	"strings"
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
	budget.Limits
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
	IncludeAssociations bool     `json:"include_associations"`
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
	RSSRead          int `json:"rss_read"`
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

// SeedSummary keeps the expression total separate from candidate row counts.
type SeedSummary struct {
	Phrase     string           `json:"phrase"`
	Kind       model.OriginKind `json:"kind"`
	TotalCount *int64           `json:"total_count"`
	Reason     string           `json:"reason"`
}
type TopicsData struct {
	UnrankedSeeds []SeedSummary    `json:"unranked_seeds,omitempty"`
	Source        model.Source     `json:"source"`
	Device        string           `json:"device"`
	Periods       analysis.Windows `json:"periods"`
	Comparison    string           `json:"comparison"`
	VolumeWeight  float64          `json:"volume_weight"`

	Coverage            Coverage            `json:"coverage"`
	Candidates          []Topic             `json:"candidates"`
	Rankings            map[string][]string `json:"rankings"`
	TrendRankings       map[string][]string `json:"trend_rankings,omitempty"`
	AssociationRankings map[string][]string `json:"association_rankings,omitempty"`
	StopReasons         []string            `json:"stop_reasons"`
}

type TopicsResult struct {
	Result
	*TopicsData
}

func (in TopicsInput) options() (research.Options, *model.Issue) {
	if in.Rankings == nil {
		in.Rankings = []string{"overall", "popular", "growing", "seasonal", "emerging", "possibly_new"}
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
	history := 100
	if in.HistoryLimit != nil {
		history = *in.HistoryLimit
	}
	device := cmp.Or(in.SourceOptions.Wordstat.Device, "all")
	o := research.Options{
		Scope:    model.Scope{Market: in.Market, Device: device, Match: "broad", Period: "rolling_30d"},
		Rankings: in.Rankings, Priority: in.RankingPriority,
		IncludeAssociations: in.IncludeAssociations,
		MaxDepth:            cmp.Or(in.MaxDepth, 1), CandidateLimit: cmp.Or(in.CandidateLimit, 100), HistoryLimit: history,
		Rank: analysis.RankOptions{
			MinVolume: in.MinVolume, MinGrowthPct: in.MinGrowthPct,
			Compare: cmp.Or(in.Compare, "previous"), VolumeWeight: weight, ResultLimit: cmp.Or(in.ResultLimit, 10),
		},
	}
	if !slices.Contains(o.Rankings, o.Priority) || history < 0 || history > 1000 || o.MaxDepth < 1 || o.MaxDepth > 10 ||
		o.CandidateLimit > 1000 || o.Rank.ResultLimit > 1000 ||
		o.CandidateLimit < 1 || o.Rank.ResultLimit < 1 || weight < 0 || weight > 1 ||
		in.MinVolume < 0 || in.MinGrowthPct < 0 || (o.Rank.Compare != "previous" && o.Rank.Compare != "year_ago") {
		return o, &model.Issue{Source: model.Service, Code: model.InvalidArgument, Message: "Invalid topic ranking or limit"}
	}
	for i, name := range in.Rankings {
		if !slices.Contains([]string{"popular", "overall", "seasonal", "growing", "emerging", "possibly_new"}, name) || slices.Contains(in.Rankings[:i], name) {
			return o, &model.Issue{Source: model.Service, Code: model.InvalidArgument, Message: "Invalid rankings"}
		}
	}
	for _, terms := range [][]string{in.TrendFilter.Include, in.TrendFilter.Exclude} {
		for _, term := range terms {
			if strings.TrimSpace(term) == "" {
				return o, &model.Issue{Source: model.Service, Code: model.InvalidArgument, Message: "Trend filter terms cannot be blank"}
			}
		}
	}
	return o, validateSeeds(in.Seeds, in.MetricsSource, device, "broad")
}

func literalWarning(words []string) model.Issue {
	list := []rune(strings.Join(words, ", "))
	if len(list) > 300 { // The schema limits the whole message to 512.
		list = append(list[:300], '…')
	}
	return model.Issue{Source: model.Service, Code: model.LiteralOnly,
		Message: "No other forms are known for: " + string(list) + ". Headlines match them only as written. Add more forms to trend_filter."}
}

type feedOrigins map[model.CandidateKey]model.Origin

// headlines returns matching RSS titles in feed order, without duplicates,
// and the number of items read.
func (s TopicsService) headlines(ctx context.Context, l *budget.Ledger, in TopicsInput, scope model.Scope, out *TopicsResult) ([]string, feedOrigins, int) {
	if !in.IncludeGoogleTrends {
		return nil, nil, 0
	}
	items, fail := trends.NewCall(ctx, s.RSS, l, s.FeedConfig, in.Market).Feed()
	if fail != nil {
		out.Issues = append(out.Issues, model.LookupIssue(model.GoogleTrendsRSS, fail.Code))
		return nil, nil, 0
	}
	f := trends.NewFilter(in.TrendFilter.Language, in.Seeds, in.TrendFilter.Include, in.TrendFilter.Exclude)
	if words := f.Literal(); len(words) > 0 {
		out.Issues = append(out.Issues, literalWarning(words))
	}
	var titles []string
	origins := make(feedOrigins)
	for _, item := range items {
		term := f.Match(item.Title)
		key := scope.Key(item.Title)
		if _, seen := origins[key]; term == "" || seen {
			continue
		}
		titles = append(titles, item.Title)
		origins[key] = model.Origin{Kind: model.RSS, MatchedTerm: &term, ApproxTraffic: item.ApproxTraffic}
	}
	return titles, origins, len(items)
}

func batchStop(call *wordstat.Call, code model.Code) model.Code {
	if call.RepeatedFailures() {
		return code
	}
	switch code {
	case model.InternalError, model.CallLimit, model.BudgetExhausted, model.Deadline, model.ProviderDenied, model.ProviderRejected, model.UnsupportedMarket, model.NotConfigured:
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
	out.Result = Result{Market: in.Market, RetrievedAt: now.Format(time.RFC3339), Status: model.Error, Issues: []model.Issue{}}
	defer func() {
		out.Usage = l.Usage()
		out.Issues = out.Usage.AppendWarning(out.Issues)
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
	if code := wordstat.Preflight(s.Config, in.Market, l, budget.Top); code != "" {
		out.Issues = append(out.Issues, metricFailure(code, 0))
		return
	}

	var rss feedOrigins
	var rssRead int
	o.Trends, rss, rssRead = s.headlines(ctx, l, in, o.Scope, &out)
	indices := make(map[model.CandidateKey]int)
	for i, p := range in.Seeds {
		key := o.Scope.Key(p)
		if _, seen := indices[key]; !seen {
			indices[key] = i
		}
	}
	call := wordstat.NewCall(ctx, s.Client, l, s.Config, in.Market)
	checked := false
	summaries := make(map[model.CandidateKey]SeedSummary)
	o.Top = func(p string) (*wordstat.Top, model.Code) {
		top, fail := call.GetTop(p, "broad", o.Scope.Device, 50)
		if fail != nil {
			i, known := indices[o.Scope.Key(p)]
			issue := metricFailure(fail.Code, i)
			if !known {
				issue.Index = nil
			}
			out.Issues = append(out.Issues, issue)
			return nil, batchStop(call, fail.Code)
		}
		if top.MissingResults || o.IncludeAssociations && top.MissingAssociations {
			out.Issues = append(out.Issues, model.LookupIssue(model.Wordstat, model.MissingCount))
		}
		checked = true
		key := o.Scope.Key(p)
		_, input := indices[key]
		_, trend := rss[key]
		if input || trend {
			summary := SeedSummary{Phrase: p, Kind: model.Seed, TotalCount: top.TotalCount, Reason: "no_matching_row"}
			if top.MissingParentCount {
				summary.Reason = string(model.MissingCount)
			}
			if !input {
				summary.Kind = model.RSS
			}
			summaries[key] = summary
		}
		return top, ""
	}
	o.History = func(row *analysis.RankInput) (sent bool, stop model.Code) {
		before := l.Usage().Dynamics
		h, fail := call.GetDynamics(row.Phrase, "broad", o.Scope.Device, span)
		if fail != nil {
			row.History, row.HistoryReason = model.Failed, fail.Code
			return l.Usage().Dynamics > before, batchStop(call, fail.Code)
		}
		row.Changes = windows.Compare(h.Points)
		row.Season = windows.Season(h.Points)
		row.History = model.Ready
		if h.Reason != "" {
			row.History, row.HistoryReason = model.Incomplete, h.Reason
		}
		if row.PreviousReason == model.InvalidProviderData || row.YearReason == model.InvalidProviderData {
			row.History, row.HistoryReason = model.Incomplete, model.InvalidProviderData
		}
		return true, ""
	}
	result := research.Walk(ctx, in.Seeds, o)
	if !checked {
		if len(out.Issues) == 0 || ctx.Err() != nil && !slices.ContainsFunc(out.Issues, func(i model.Issue) bool { return i.Code == model.Deadline }) {
			out.Issues = append(out.Issues, model.Issue{Source: model.Service, Code: model.Deadline, Message: "Topic search cancelled"})
		}
		return
	}
	out.finishTopics(result, o, windows, in.IncludeGoogleTrends, rss, indices)
	out.Coverage.RSSRead = rssRead
	for _, row := range result.Rows {
		delete(summaries, row.Key)
	}
	for _, seed := range slices.Concat(in.Seeds, o.Trends) {
		key := o.Scope.Key(seed)
		if summary, ok := summaries[key]; ok {
			if reason := result.OmittedSeeds[key]; reason != "" {
				summary.Reason = reason
			}
			out.UnrankedSeeds = append(out.UnrankedSeeds, summary)
			delete(summaries, key)
		}
	}
	return
}

func (out *TopicsResult) finishTopics(result research.Result, o research.Options, windows analysis.Windows, includeTrends bool, rss feedOrigins, indices map[model.CandidateKey]int) {
	out.TopicsData = &TopicsData{
		Source: model.Wordstat, Device: o.Scope.Device, Periods: windows, Comparison: o.Rank.Compare, VolumeWeight: o.Rank.VolumeWeight,
		StopReasons: result.Stops, Candidates: make([]Topic, 0, len(result.Rows)),
		Coverage: Coverage{Found: result.Found, Admitted: len(result.Rows), HistoryAttempted: result.HistoryAttempted, RSSSelected: len(rss)},
	}
	// Normalize scores and apply result_limit independently in each group.
	trendEnd := result.DirectCount + result.TrendCount
	details := make(map[string]analysis.Assessment, len(result.Rows))
	rank := func(rows []analysis.RankInput) map[string][]string {
		ranks, assessments := rankTopics(rows, o)
		maps.Copy(details, assessments)
		return ranks
	}
	out.Rankings = rank(result.Rows[:result.DirectCount])
	if includeTrends {
		out.TrendRankings = rank(result.Rows[result.DirectCount:trendEnd])
	}
	if o.IncludeAssociations {
		out.AssociationRankings = rank(result.Rows[trendEnd:])
	}
	for i, row := range result.Rows {
		origins := row.Origins
		if origin, ok := rss[row.Key]; ok {
			if _, userSeed := indices[row.Key]; !userSeed {
				origins = slices.DeleteFunc(origins, func(o model.Origin) bool { return o.Kind == model.Seed })
			}
			origins = append(origins, origin)
		}
		d := details[row.ID]
		switch {
		case i >= trendEnd:
			d.Reasons = append(d.Reasons, "association_only")
		case i >= result.DirectCount:
			d.Reasons = append(d.Reasons, "trend_only")
		}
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
		// Round only the response, after ranking with full precision.
		row.SeasonIndex = rounded(row.SeasonIndex)
		row.ChangePct, row.YoYPct = rounded(row.ChangePct), rounded(row.YoYPct)
		out.Candidates = append(out.Candidates, Topic{
			ID: row.ID, Phrase: row.Phrase, Depth: row.Depth, Origins: origins, Count30D: row.Count30D,
			Changes: row.Changes, Season: row.Season, History: row.History, Score: rounded(d.Score), Reasons: d.Reasons,
		})
	}
	out.Coverage.Unverified = len(result.Rows) - out.Coverage.HistoryComplete
	for _, stop := range result.Stops {
		code := model.Code(stop)
		switch code {
		case model.CandidateLimit, model.HistoryLimit, model.CallLimit, model.BudgetExhausted, model.Deadline:
		default:
			continue
		}
		if !slices.ContainsFunc(out.Issues, func(i model.Issue) bool { return i.Code == code }) {
			message := "Topic search stopped by service limit"
			if code == model.HistoryLimit {
				message = "History coverage is limited. Empty rankings do not rule out growth among unchecked candidates."
			}
			out.Issues = append(out.Issues, model.Issue{Source: model.Service, Code: code, Message: message})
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

func rankTopics(rows []analysis.RankInput, o research.Options) (map[string][]string, map[string]analysis.Assessment) {
	ranks, details := analysis.Rank(rows, o.Rank)
	selected := make(map[string][]string, len(o.Rankings))
	for _, name := range o.Rankings {
		selected[name] = ranks[name]
	}
	return selected, details
}

func rounded(value *float64) *float64 {
	if value == nil {
		return nil
	}
	v := math.Round(*value*100) / 100
	if v == 0 {
		return new(float64)
	}
	return &v
}
