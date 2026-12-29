package analysis

import (
	"time"

	"github.com/InstaRobot/search-stat/internal/model"
)

// Season has a nil index for insufficient data and a month only for confirmed peaks.
type Season struct {
	PeakMonth   *int64   `json:"peak_month"`
	SeasonIndex *float64 `json:"season_index"`
}

// Season compares the two consecutive 12-month windows ending with Recent.
func (w Windows) Season(points []model.Point) Season {
	last, err := time.Parse(time.DateOnly, w.Recent.To)
	if err != nil {
		return Season{}
	}
	counts := make(map[string]*int64, len(points))
	for _, p := range points {
		counts[p.Date] = p.Count
	}

	first := last.AddDate(0, 0, 1).AddDate(-2, 0, 0)
	var years [2][12]float64
	var totals [2]float64
	for i := range 24 {
		d := first.AddDate(0, i, 0)
		n := counts[d.Format(time.DateOnly)]
		if n == nil || *n < 0 {
			return Season{}
		}
		years[i/12][d.Month()-1] = float64(*n)
		totals[i/12] += float64(*n)
	}
	if totals[0] == 0 || totals[1] == 0 {
		return Season{}
	}

	// Calendar order resolves equal ratios in favor of the smaller month.
	var best float64
	var month int64
	for m := range 12 {
		ratio := min(12*years[0][m]/totals[0], 12*years[1][m]/totals[1])
		if ratio > best {
			best, month = ratio, int64(m+1)
		}
	}
	result := Season{SeasonIndex: &best}
	if best >= 1.5 {
		result.PeakMonth = &month
	}
	return result
}
