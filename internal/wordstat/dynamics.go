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

func (r HistoryRange) Len() int { return len(r.starts) }

// The API rejects older history only after a request that may be charged. Its
// documentation has no limits. These were observed on 2026-12-30.
const dailyHistory = 60 * 24 * time.Hour

var firstWeeklyAndMonthly = time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC)

// oldestPeriod returns the first date accepted at the given time.
func oldestPeriod(period string, now time.Time) time.Time {
	if period != "day" {
		return firstWeeklyAndMonthly
	}
	const day = 24 * time.Hour
	return now.UTC().Add(day - 1 - dailyHistory).Truncate(day)
}

func NewHistoryRange(period, from, to string, now time.Time) (HistoryRange, *model.Issue) {
	invalid := &model.Issue{Code: model.InvalidArgument, Source: model.Service, Message: "Expected complete UTC periods"}
	a, e1 := time.Parse(time.DateOnly, from)
	b, e2 := time.Parse(time.DateOnly, to)
	if e1 != nil || e2 != nil || a.After(b) || b.AddDate(0, 0, 1).After(now.UTC()) {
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
	if oldest := oldestPeriod(period, now); a.Before(oldest) {
		return HistoryRange{}, &model.Issue{Code: model.InvalidArgument, Source: model.Service,
			Message: "Wordstat has no " + period + " history before " + oldest.Format(time.DateOnly) + ". Move from to this date or later."}
	}
	for d := a; !d.After(b); d = d.AddDate(0, months, days) {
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
	lookup := sync.OnceValues(func() (result *History, fail *provider.Failure) {
		defer func() { c.observe(fail) }()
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
			Count wireCount
			Share *json.Number
		}
	}
	invalid := &provider.Failure{Code: model.InvalidProviderData}
	if !decodeResponse(data, &raw, "results") {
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
		if !ok || d.IsZero() || !d.Equal(d.Truncate(24*time.Hour)) {
			return nil, invalid
		}
		var share *float64
		if row.Share != nil {
			v, err := row.Share.Float64()
			if err != nil || !(v >= 0 && v <= 100) {
				return nil, invalid
			}
			share = &v
		}
		// Leave absent observations unknown. A valid duplicate can fill a gap.
		if row.Count.value == nil {
			continue
		}
		p := &h.Points[i]
		if !seen[i] {
			seen[i] = true
			p.Count, p.Share = row.Count.value, share
			continue
		}
		// A third observation cannot restore an already disputed point.
		if p.Count == nil || *p.Count != *row.Count.value || (share != nil && p.Share != nil && *share != *p.Share) {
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
