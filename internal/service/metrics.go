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
	budget.Limits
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
	Result
	*MetricsData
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
	out := MetricsResult{Result: Result{Market: in.Market, Status: model.Error, Issues: []model.Issue{}}}
	var span wordstat.HistoryRange
	data, issue := prepareMetrics(in)
	if issue == nil && in.Window == "history" {
		span, issue = wordstat.NewHistoryRange(in.Period, in.From, in.To, now())
		// Allow ~200 bytes per point for both copies. A new paid result
		// must fit together with the preceding rows, even repeated ones.
		// A duplicate-only tail costs nothing and can be trimmed at encoding.
		const maxPaidPoints = 20000
		if issue == nil && len(in.Phrases)*span.Len() > maxPaidPoints {
			scope := model.Scope{Match: in.Match}
			seen := make(map[model.CandidateKey]bool)
			for i, p := range in.Phrases {
				key := scope.Key(p)
				if !seen[key] && (i+1)*span.Len() > maxPaidPoints {
					issue = &model.Issue{Code: model.ResponseLimit, Source: model.Service, Message: "Split history into batches of at most 20000 periods across phrases"}
					break
				}
				seen[key] = true
			}
		}
	}
	if issue != nil {
		out.Issues = append(out.Issues, *issue)
	} else if code := wordstat.Preflight(s.Config, in.Market, ledger, budget.Top); code != "" {
		out.Issues = append(out.Issues, metricFailure(code, 0))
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
	out.Issues = out.Usage.AppendWarning(out.Issues)
	out.RetrievedAt = now().UTC().Format(time.RFC3339)
	return out
}

func validateBatch(phrases []string, source model.Source, device string) *model.Issue {
	if source != "" && source != model.Wordstat {
		return &model.Issue{Code: model.UnsupportedMetric, Source: model.GoogleTrendsRSS, Message: "Тренды не содержат месячной частотности."}
	}
	if len(phrases) < 1 || len(phrases) > 100 {
		return &model.Issue{Code: model.InvalidArgument, Source: model.Service, Message: "Expected 1 to 100 phrases"}
	}
	switch device {
	case "all", "desktop", "phone", "tablet":
		return nil
	default:
		return &model.Issue{Code: model.InvalidArgument, Source: model.Service, Message: "Unknown device"}
	}
}

func validateSeeds(seeds []string, source model.Source, device, match string) *model.Issue {
	if issue := validateBatch(seeds, source, device); issue != nil {
		return issue
	}
	for i, p := range seeds {
		if _, issue := wordstat.Expression(p, match, "rolling_30d"); issue != nil {
			issue.Index = &i
			return issue
		}
	}
	return nil
}

// Validate the entire batch before spending any of its budget.
func prepareMetrics(in MetricsInput) (*MetricsData, *model.Issue) {
	if issue := validateBatch(in.Phrases, in.Source, in.Device); issue != nil {
		return nil, issue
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
	var stop model.Code
	for i := range data.Rows {
		row := &data.Rows[i]
		if stop != "" {
			row.Reason = &stop
			continue
		}
		if row.Window == "history" {
			history, fail := call.GetDynamics(row.Phrase, row.Match, data.Device, span)
			if fail != nil {
				row.Reason = &fail.Code
				stop = batchStop(call, fail.Code)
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
			stop = batchStop(call, fail.Code)
			issues = append(issues, metricFailure(fail.Code, i))
			continue
		}
		checked++
		row.Expression = top.Expression
		count, code := rollingCount(top, row.Match)
		row.Count30D = count
		if code != "" {
			row.Reason = &code
			message := "Нет строки с точным совпадением."
			if code == model.MissingCount {
				message = "Wordstat не передал число запросов."
			} else if code == model.ConflictingCount && count == nil {
				message = "Частота строки больше итога Wordstat. Точная частота неизвестна."
			} else if code == model.ConflictingCount {
				message = "Для точного совпадения получены разные значения. Выбрано наибольшее."
			}
			issues = append(issues, model.Issue{Code: code, Source: model.Wordstat, Index: &i, Message: message})
		}
	}
	return checked, issues
}

func rollingCount(top *wordstat.Top, match string) (*int64, model.Code) {
	if match != "exact" {
		if top.TotalCount == nil {
			return nil, model.MissingCount
		}
		return top.TotalCount, ""
	}
	scope := model.Scope{Match: match}
	key := scope.Key(top.Parent)
	var count *int64
	var code model.Code
	for _, row := range top.Results {
		if scope.Key(row.Phrase) != key {
			continue
		}
		if count != nil && row.Count != *count {
			code = model.ConflictingCount
		}
		if count == nil || row.Count > *count {
			count = &row.Count
		}
	}
	if count != nil && top.TotalCount != nil && *count > *top.TotalCount {
		return nil, model.ConflictingCount
	}
	if count == nil {
		if top.MissingParentCount {
			return nil, model.MissingCount
		}
		return nil, model.NoExactMatch
	}
	return count, code
}

func metricFailure(code model.Code, index int) model.Issue {
	issue := model.LookupIssue(model.Wordstat, code)
	if code != model.NotConfigured {
		issue.Index = &index
	}
	return issue
}
