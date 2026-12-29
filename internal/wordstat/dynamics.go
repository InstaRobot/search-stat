package wordstat

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

type HistoryRange struct {
	period, wirePeriod string
	from, to           time.Time
	starts             []string
}

func NewHistoryRange(period, from, to string, now time.Time) (HistoryRange, *model.Issue) {
	invalid := &model.Issue{Code: model.InvalidArgument, Source: model.Service, Message: "Expected up to 10000 complete UTC periods"}
	a, e1 := time.Parse(time.DateOnly, from)
	b, e2 := time.Parse(time.DateOnly, to)
	if e1 != nil || e2 != nil || a.Year() < 1 || a.After(b) || b.AddDate(0, 0, 1).After(now.UTC()) {
		return HistoryRange{}, invalid
	}
	r := HistoryRange{period: period, from: a, to: b}
	var months, days int
	switch period {
	case "day":
		r.wirePeriod, days = "PERIOD_DAILY", 1
	case "week":
		if a.Weekday() != time.Monday || b.Weekday() != time.Sunday {
			return HistoryRange{}, invalid
		}
		r.wirePeriod, days = "PERIOD_WEEKLY", 7
	case "month":
		if a.Day() != 1 || b.AddDate(0, 0, 1).Day() != 1 {
			return HistoryRange{}, invalid
		}
		r.wirePeriod, months = "PERIOD_MONTHLY", 1
	default:
		return HistoryRange{}, invalid
	}
	for d := a; !d.After(b); d = d.AddDate(0, months, days) {
		if len(r.starts) == 10000 {
			return HistoryRange{}, invalid
		}
		r.starts = append(r.starts, d.Format(time.DateOnly))
	}
	return r, nil
}

// History is shared read-only within a call. Reason describes incomplete points.
type History struct {
	Points []model.Point
	Reason model.Code
}
type dynamicsLookup func() (*History, *provider.Failure)

func (c *Call) GetDynamics(phrase, match, device string, span HistoryRange) (*History, *provider.Failure) {
	if len(span.starts) == 0 || !validDevice(device) {
		return nil, &provider.Failure{Code: model.InvalidArgument}
	}
	expr, issue := Expression(phrase, match, span.period)
	if issue != nil {
		return nil, &provider.Failure{Code: issue.Code}
	}
	scope := model.Scope{Device: device, Match: match, Period: span.period}
	key := model.RequestKey{CandidateKey: scope.Key(phrase), Method: "dynamics", From: span.from.Format(time.RFC3339), To: span.to.Format(time.RFC3339)}
	lookup := sync.OnceValues(func() (*History, *provider.Failure) {
		data, fail := c.Request(budget.Dynamics, map[string]any{
			"phrase": expr, "devices": []string{"DEVICE_" + strings.ToUpper(device)},
			"period": span.wirePeriod, "fromDate": key.From, "toDate": key.To,
		})
		if fail != nil {
			return nil, fail
		}
		return parseDynamics(data, span)
	})
	shared, _ := c.dynamics.LoadOrStore(key, dynamicsLookup(lookup))
	return shared.(dynamicsLookup)()
}

func parseDynamics(data []byte, span HistoryRange) (*History, *provider.Failure) {
	var raw struct {
		Results []struct {
			Date  time.Time
			Count string
			Share *json.Number
		}
	}
	invalid := &provider.Failure{Code: model.InvalidProviderData}
	if json.Unmarshal(data, &raw) != nil || raw.Results == nil {
		return nil, invalid
	}
	h := &History{Points: make([]model.Point, len(span.starts))}
	indexes := make(map[string]int, len(span.starts))
	for i, date := range span.starts {
		indexes[date] = i
		h.Points[i].Date = date
	}
	seen := make([]bool, len(h.Points))
	for _, row := range raw.Results {
		d := row.Date.UTC()
		i, ok := indexes[d.Format(time.DateOnly)]
		count, valid := parseCount(row.Count)
		if !ok || d.IsZero() || !d.Equal(d.Truncate(24*time.Hour)) || !valid {
			return nil, invalid
		}
		var share *float64
		if row.Share != nil {
			v, err := row.Share.Float64()
			if err != nil || !(v >= 0 && v <= 1) {
				return nil, invalid
			}
			share = &v
		}
		p := &h.Points[i]
		if !seen[i] {
			seen[i] = true
			p.Count, p.Share = &count, share
			continue
		}
		// A third observation cannot restore an already disputed point.
		if p.Count == nil || *p.Count != count || (share != nil && p.Share != nil && *share != *p.Share) {
			p.Count, p.Share = nil, nil
			h.Reason = model.InvalidProviderData
		} else if p.Share == nil {
			p.Share = share
		}
	}
	for _, ok := range seen {
		if !ok && h.Reason == "" {
			h.Reason = model.MissingPeriod
			break
		}
	}
	return h, nil
}
