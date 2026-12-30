package service

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
	"github.com/InstaRobot/search-stat/internal/trends"
	"github.com/InstaRobot/search-stat/internal/wordstat"
)

var marketCode = regexp.MustCompile("^[A-Z]{2}$")

// Result holds the fields common to all tool responses, including errors.
type Result struct {
	Market      string        `json:"market"`
	RetrievedAt string        `json:"retrieved_at"`
	Status      model.Status  `json:"status"`
	Issues      []model.Issue `json:"issues"`
	Usage       budget.Usage  `json:"usage"`
}

func (r Result) Metadata() Result { return r }

func (r *Result) finish(l *budget.Ledger, now func() time.Time, useful bool) {
	if now == nil {
		now = time.Now
	}
	r.RetrievedAt = now().UTC().Format(time.RFC3339)
	r.Usage = l.Usage()
	r.Issues = r.Usage.AppendWarning(r.Issues)
	switch {
	case !useful:
		r.Status = model.Error
	case len(r.Issues) > 0:
		r.Status = model.Partial
	default:
		r.Status = model.OK
		r.Issues = []model.Issue{}
	}
}

type CapabilitiesInput struct {
	Market  string         `json:"market"`
	Sources []model.Source `json:"sources"`
}
type Capability struct {
	Source          model.Source `json:"source"`
	Configured      bool         `json:"configured"`
	MarketSupported *bool        `json:"market_supported"`
	DataConfirmed   *bool        `json:"data_confirmed"`
	Evidence        string       `json:"evidence"`
	Metrics         []string     `json:"metrics"`
	Devices         []string     `json:"devices"`
	Constraints     []string     `json:"constraints"`
}
type CapabilitiesResult struct {
	Result
	Capabilities []Capability `json:"capabilities,omitempty"`
}

func (s TopicsService) capability(ctx context.Context, l *budget.Ledger, market string, source model.Source) (Capability, *provider.Failure) {
	c := Capability{Source: source, Evidence: "unverified"}
	var fail *provider.Failure
	if source == model.Wordstat {
		c.Configured = s.Config.Enabled
		c.Metrics = []string{"ideas", "count_30d", "history", "regions"}
		c.Devices = []string{"all", "desktop", "phone", "tablet"}
		c.Constraints = []string{"monthly_weekly_plus_only", "one_market_per_call"}
		if !c.Configured {
			return c, &provider.Failure{Code: model.NotConfigured}
		}
		_, fail = wordstat.NewCall(ctx, s.Client, l, s.Config, market).Resolve()
		if fail == nil || (fail.Code == model.UnsupportedMarket && l.Usage().Tree > 0) {
			c.Evidence = "tree"
		}
	} else {
		c.Configured = s.FeedConfig.Enabled
		c.Metrics = []string{"trending_now"}
		c.Devices = []string{}
		c.Constraints = []string{"trending_only", "no_monthly_volume"}
		var items []trends.Item
		items, fail = trends.NewCall(ctx, s.RSS, l, s.FeedConfig, market).Feed()
		if fail == nil {
			c.Evidence = "rss"
			c.DataConfirmed = new(len(items) > 0)
		}
	}
	// A denied or failed lookup says nothing about coverage.
	if fail == nil || fail.Code == model.UnsupportedMarket {
		c.MarketSupported = new(fail == nil)
	}
	return c, fail
}

func (s TopicsService) SearchCapabilities(ctx context.Context, l *budget.Ledger, in CapabilitiesInput) (out CapabilitiesResult) {
	out.Market = in.Market
	if in.Sources == nil {
		in.Sources = []model.Source{model.Wordstat, model.GoogleTrendsRSS}
	}
	valid := marketCode.MatchString(in.Market) && len(in.Sources) > 0 && len(in.Sources) <= 2
	for i, src := range in.Sources {
		valid = valid && (src == model.Wordstat || src == model.GoogleTrendsRSS) && !slices.Contains(in.Sources[:i], src)
	}
	if !valid {
		out.Issues = []model.Issue{{Code: model.InvalidArgument, Source: model.Service, Message: "Invalid market or sources"}}
		out.finish(l, s.Now, false)
		return out
	}
	for _, src := range in.Sources {
		c, fail := s.capability(ctx, l, in.Market, src)
		out.Capabilities = append(out.Capabilities, c)
		if fail != nil {
			out.Issues = append(out.Issues, model.LookupIssue(src, fail.Code))
		}
	}
	if len(out.Issues) == len(in.Sources) && !slices.ContainsFunc(out.Capabilities, func(c Capability) bool { return c.Configured }) {
		out.Capabilities = nil
		out.Issues = []model.Issue{{Source: model.Service, Code: model.NotConfigured, Message: "Источник выключен."}}
	}
	out.finish(l, s.Now, len(out.Capabilities) > 0)
	return out
}

type IdeasInput struct {
	budget.Limits
	Market string       `json:"market"`
	Seeds  []string     `json:"seeds"`
	Device string       `json:"device"`
	Match  string       `json:"match"`
	Source model.Source `json:"source"`
	Limit  int          `json:"limit"`
}
type Idea struct {
	Phrase   string         `json:"phrase"`
	Origins  []model.Origin `json:"origins"`
	Count30D int64          `json:"count_30d"`
}
type IdeasData struct {
	Source model.Source `json:"source"`
	Device string       `json:"device"`
	Items  []Idea       `json:"items"`
	// Associations are phrases that Wordstat returned only as related.
	Associations []Idea `json:"associations"`
}
type IdeasResult struct {
	Result
	*IdeasData
}

func (s MetricsService) KeywordIdeas(ctx context.Context, l *budget.Ledger, in IdeasInput) (out IdeasResult) {
	out.Market = in.Market
	defer func() { out.finish(l, s.Now, out.IdeasData != nil) }()
	in.Device = cmp.Or(in.Device, "all")
	in.Match = cmp.Or(in.Match, "broad")
	in.Limit = cmp.Or(in.Limit, 50)
	if !marketCode.MatchString(in.Market) || in.Limit < 1 || in.Limit > 2000 || (in.Source != "" && in.Source != model.Wordstat) {
		out.Issues = []model.Issue{{Code: model.InvalidArgument, Source: model.Service, Message: "Invalid market, source or limit"}}
		return out
	}
	if issue := validateSeeds(in.Seeds, in.Source, in.Device, in.Match); issue != nil {
		out.Issues = []model.Issue{*issue}
		return out
	}
	if code := wordstat.Preflight(s.Config, in.Market, l, budget.Top); code != "" {
		out.Issues = []model.Issue{metricFailure(code, 0)}
		return out
	}
	call := wordstat.NewCall(ctx, s.Client, l, s.Config, in.Market)
	scope := model.Scope{Market: in.Market, Device: in.Device, Match: in.Match, Period: "rolling_30d"}
	var ideas model.Candidates
	checked := false
	for i, seed := range in.Seeds {
		top, fail := call.GetTop(seed, in.Match, in.Device, in.Limit)
		if fail != nil {
			out.Issues = append(out.Issues, metricFailure(fail.Code, i))
			if batchStop(call, fail.Code) != "" {
				break
			}
			continue
		}
		if top.MissingResults || top.MissingAssociations {
			out.Issues = append(out.Issues, metricFailure(model.MissingCount, i))
		}
		checked = true
		top.AddIdeas(&ideas, scope, 1)
	}
	if !checked {
		return out
	}
	slices.SortFunc(ideas.Items, func(a, b *model.Candidate) int {
		return cmp.Or(cmp.Compare(*b.Count30D, *a.Count30D), cmp.Compare(a.Key.Phrase, b.Key.Phrase))
	})
	// Limit each group separately. Associations are usually more popular
	// and would otherwise displace the refinements.
	out.IdeasData = &IdeasData{Source: model.Wordstat, Device: in.Device, Items: []Idea{}, Associations: []Idea{}}
	for _, c := range ideas.Items {
		list := &out.Items
		if c.CountKind == model.Associations {
			list = &out.Associations
		}
		if len(*list) == in.Limit {
			continue
		}
		*list = append(*list, Idea{Phrase: c.Phrase, Origins: c.Origins, Count30D: *c.Count30D})
		if c.CountReason != "" {
			out.Issues = append(out.Issues, model.Issue{Code: c.CountReason, Source: model.Wordstat, Message: "Wordstat returned conflicting counts for an idea"})
		}
	}
	return out
}
