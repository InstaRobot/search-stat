// Package service coordinates search tools within a single invocation.
package service

import (
	"context"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/wordstat"
)

type MetricsService struct {
	Client wordstat.Client
	Config config.Wordstat
	Now    func() time.Time
}

type MetricsInput struct {
	Window  string       `json:"window"`
	Period  string       `json:"period"`
	From    string       `json:"from"`
	To      string       `json:"to"`
	Market  string       `json:"market"`
	Phrases []string     `json:"phrases"`
	Match   string       `json:"match"`
	Device  string       `json:"device"`
	Source  model.Source `json:"source"`
}

type MetricRow struct {
	Phrase     string        `json:"phrase"`
	Expression string        `json:"expression"`
	Match      string        `json:"match"`
	Window     string        `json:"window"`
	Count30D   *int64        `json:"count_30d"`
	Points     []model.Point `json:"points"`
	Reason     *model.Code   `json:"reason"`
}

type MetricsRange struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type MetricsData struct {
	Source model.Source  `json:"source"`
	Device string        `json:"device"`
	Rows   []MetricRow   `json:"rows"`
	Period *string       `json:"period"`
	Range  *MetricsRange `json:"range"`
}

type MetricsResult struct {
	Market      string        `json:"market"`
	Status      model.Status  `json:"status"`
	RetrievedAt string        `json:"retrieved_at"`
	Issues      []model.Issue `json:"issues"`
	Usage       budget.Usage  `json:"usage"`
	*MetricsData
}

func (s MetricsService) Rolling(ctx context.Context, ledger *budget.Ledger, in MetricsInput) MetricsResult {
	in.Window = "rolling_30d"
	return s.KeywordMetrics(ctx, ledger, in)
}

func (s MetricsService) KeywordMetrics(ctx context.Context, ledger *budget.Ledger, in MetricsInput) MetricsResult {
	now := s.Now
	if now == nil {
		now = time.Now
	}
	if in.Device == "" {
		in.Device = "all"
	}
	if in.Match == "" {
		in.Match = "broad"
	}
	out := MetricsResult{Market: in.Market, Status: model.Error, Issues: []model.Issue{}}
	var span wordstat.HistoryRange
	data, issue := prepareMetrics(in)
	if issue == nil && in.Window == "history" {
		span, issue = wordstat.NewHistoryRange(in.Period, in.From, in.To, now())
	}
	if issue != nil {
		out.Issues = append(out.Issues, *issue)
	} else if !s.Config.Enabled {
		out.Issues = append(out.Issues, model.Issue{Source: model.Wordstat, Code: model.NotConfigured, Message: "Wordstat is disabled"})
	} else if left := ledger.Usage().RemainingKopecks; left != nil && *left < budget.MetricKopecks {
		// No phrase can be checked, so even the free region lookup is unnecessary.
		out.Issues = append(out.Issues, metricFailure(model.BudgetExhausted, 0))
	} else {
		call := wordstat.NewCall(ctx, s.Client, ledger, s.Config, in.Market)
		checked, issues := lookupMetrics(call, data, span)
		out.Issues = append(out.Issues, issues...)
		if checked > 0 {
			out.MetricsData = data
			out.Status = model.OK
			if len(out.Issues) > 0 {
				out.Status = model.Partial
			}
		}
	}
	out.Usage = ledger.Usage()
	if out.Usage.Uncertain {
		out.Issues = append(out.Issues, model.Issue{Code: model.CostUncertain, Source: model.Service, Message: "Final charge is unknown"})
	}
	out.RetrievedAt = now().UTC().Format(time.RFC3339)
	return out
}

// Validate the entire batch before spending any of its budget.
func prepareMetrics(in MetricsInput) (*MetricsData, *model.Issue) {
	if in.Source != "" && in.Source != model.Wordstat {
		return nil, &model.Issue{Code: model.UnsupportedMetric, Source: model.GoogleTrendsRSS, Message: "Тренды не содержат месячной частотности."}
	}
	if len(in.Phrases) < 1 || len(in.Phrases) > 100 {
		return nil, &model.Issue{Code: model.InvalidArgument, Source: model.Service, Message: "Expected 1 to 100 phrases"}
	}
	switch in.Device {
	case "all", "desktop", "phone", "tablet":
	default:
		return nil, &model.Issue{Code: model.InvalidArgument, Source: model.Service, Message: "Unknown device"}
	}
	data := &MetricsData{Source: model.Wordstat, Device: in.Device, Rows: make([]MetricRow, len(in.Phrases))}
	period := in.Window
	switch in.Window {
	case "history":
		period = in.Period
		data.Period = &in.Period
		data.Range = &MetricsRange{From: in.From, To: in.To}
	case "rolling_30d":
		if in.Period != "" || in.From != "" || in.To != "" {
			return nil, &model.Issue{Code: model.InvalidArgument, Source: model.Service, Message: "Rolling window cannot include history parameters"}
		}
	default:
		return nil, &model.Issue{Code: model.InvalidArgument, Source: model.Service, Message: "Unknown metrics window"}
	}
	for i, p := range in.Phrases {
		expr, issue := wordstat.Expression(p, in.Match, period)
		if issue != nil {
			issue.Index = &i
			return nil, issue
		}
		data.Rows[i] = MetricRow{Phrase: p, Expression: expr, Match: in.Match, Window: in.Window, Points: []model.Point{}}
	}
	return data, nil
}

func lookupMetrics(call *wordstat.Call, data *MetricsData, span wordstat.HistoryRange) (int, []model.Issue) {
	var issues []model.Issue
	checked := 0
	for i := range data.Rows {
		row := &data.Rows[i]
		if row.Window == "history" {
			history, fail := call.GetDynamics(row.Phrase, row.Match, data.Device, span)
			if fail != nil {
				row.Reason = &fail.Code
				issues = append(issues, metricFailure(fail.Code, i))
				continue
			}
			checked++
			row.Points = history.Points
			if history.Reason != "" {
				row.Reason = &history.Reason
				issue := metricFailure(history.Reason, i)
				issue.Message = "Conflicting Wordstat observations for the same date"
				if history.Reason == model.MissingPeriod {
					issue.Message = "Wordstat history is missing one or more periods"
				}
				issues = append(issues, issue)
			}
			continue
		}
		top, fail := call.GetTop(row.Phrase, row.Match, data.Device, 50)
		if fail != nil {
			row.Reason = &fail.Code
			issues = append(issues, metricFailure(fail.Code, i))
			continue
		}
		checked++
		row.Expression = top.Expression
		row.Count30D = rollingCount(top, row.Match)
		if row.Count30D == nil {
			row.Reason = new(model.NoExactMatch)
			issues = append(issues, model.Issue{Code: model.NoExactMatch, Source: model.Wordstat, Index: &i, Message: "Нет строки с точным совпадением."})
		}
	}
	return checked, issues
}

func rollingCount(top *wordstat.Top, match string) *int64 {
	if match != "exact" {
		return &top.TotalCount
	}
	scope := model.Scope{Match: match}
	key := scope.Key(top.Parent)
	for _, row := range top.Results {
		if scope.Key(row.Phrase) == key {
			return &row.Count
		}
	}
	return nil
}

func metricFailure(code model.Code, index int) model.Issue {
	issue := model.Issue{Code: code, Source: model.Wordstat, Index: &index, Message: "Wordstat lookup failed"}
	switch code {
	case model.RateLimited, model.ProviderTimeout, model.ProviderUnavailable:
		issue.Retryable = true
	case model.CallLimit, model.BudgetExhausted, model.Deadline:
		issue.Source = model.Service
		issue.Message = "Lookup stopped by service limit"
	}
	return issue
}
