// Package analysis compares monthly Wordstat demand for one candidate at a time.
package analysis

import (
	"slices"
	"time"

	"github.com/InstaRobot/search-stat/internal/model"
)

type Period struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type Windows struct {
	Recent   Period `json:"recent"`
	Previous Period `json:"previous"`
	YearAgo  Period `json:"year_ago"`
}

// NewWindows uses the call's fixed timestamp and excludes the current UTC month.
func NewWindows(now time.Time, months int) (Windows, *model.Issue) {
	if months < 1 || months > 6 {
		return Windows{}, &model.Issue{Code: model.InvalidArgument, Source: model.Service, Message: "Expected 1 to 6 months"}
	}
	now = now.UTC()
	end := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	period := func(until time.Time) Period {
		return Period{From: until.AddDate(0, -months, 0).Format(time.DateOnly), To: until.AddDate(0, 0, -1).Format(time.DateOnly)}
	}
	return Windows{Recent: period(end), Previous: period(end.AddDate(0, -months, 0)), YearAgo: period(end.AddDate(-1, 0, 0))}, nil
}

type Changes struct {
	Recent        *int64   `json:"recent"`
	Previous      *int64   `json:"previous"`
	YearAgo       *int64   `json:"year_ago"`
	ChangePct     *float64 `json:"change_pct"`
	YoYPct        *float64 `json:"yoy_pct"`
	DeltaPrevious *int64   `json:"delta_previous"`
	DeltaYear     *int64   `json:"delta_year"`
	// The part of the previous window that Wordstat reported.
	PreviousKnown       *int64 `json:"previous_known"`
	PreviousKnownMonths int    `json:"previous_known_months"`
	// UnknownBaseDelta is set when Wordstat reports no count for the whole
	// year-ago window while recent demand exceeds everything known before it.
	UnknownBaseDelta *int64     `json:"-"`
	PreviousReason   model.Code `json:"-"`
	YearReason       model.Code `json:"-"`
}

const maxJSONCount = 1<<53 - 1

// counts returns one entry per month, nil where Wordstat reported nothing.
func (p Period) counts(all map[string]*int64) []*int64 {
	first, err := time.Parse(time.DateOnly, p.From)
	if err != nil {
		return nil
	}
	var counts []*int64
	for d := first; d.Format(time.DateOnly) <= p.To; d = d.AddDate(0, 1, 0) {
		counts = append(counts, all[d.Format(time.DateOnly)])
	}
	return counts
}

func (p Period) unreported(all map[string]*int64) bool {
	return !slices.ContainsFunc(p.counts(all), func(count *int64) bool { return count != nil })
}

func (p Period) sum(counts map[string]*int64) (*int64, model.Code) {
	months := p.counts(counts)
	if len(months) == 0 {
		return nil, model.MissingPeriod
	}
	var total int64
	for _, count := range months {
		if count == nil {
			return nil, model.MissingPeriod
		}
		if *count < 0 || *count > maxJSONCount-total {
			return nil, model.InvalidProviderData
		}
		total += *count
	}
	return &total, ""
}

// Compare expects normalized monthly points from a single history. Percentages
// retain full precision for ranking until the response is formatted.
func (w Windows) Compare(points []model.Point) Changes {
	counts := make(map[string]*int64, len(points))
	for _, p := range points {
		counts[p.Date] = p.Count
	}
	recent, reason := w.Recent.sum(counts)
	previous, prevReason := w.Previous.sum(counts)
	yearAgo, yearReason := w.YearAgo.sum(counts)
	compare := func(base *int64, baseReason model.Code) (*int64, *float64, model.Code) {
		if reason != "" {
			return nil, nil, reason
		}
		if baseReason != "" {
			return nil, nil, baseReason
		}
		delta := *recent - *base
		if *base == 0 {
			return &delta, nil, model.ZeroBase
		}
		pct := 100 * float64(delta) / float64(*base)
		return &delta, &pct, ""
	}
	c := Changes{Recent: recent, Previous: previous, YearAgo: yearAgo}
	c.DeltaPrevious, c.ChangePct, c.PreviousReason = compare(previous, prevReason)
	c.DeltaYear, c.YoYPct, c.YearReason = compare(yearAgo, yearReason)
	// A missing month is unknown, not zero. Known months give the least the
	// previous window could be.
	var known int64
	for _, count := range w.Previous.counts(counts) {
		if count != nil && *count >= 0 && *count <= maxJSONCount-known {
			known += *count
			c.PreviousKnownMonths++
		}
	}
	if c.PreviousKnownMonths > 0 {
		c.PreviousKnown = &known
	}
	if recent != nil && *recent > known && w.YearAgo.unreported(counts) {
		c.UnknownBaseDelta = new(*recent - known)
	}
	return c
}
