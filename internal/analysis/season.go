package analysis

import (
	"math/big"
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
	// Twelve valid JSON counts and 12 times any single count fit in int64.
	var years [2][12]int64
	var totals [2]int64
	var firstHalfActive [2]int
	var previous int64
	var rising, falling bool
	for i := range 24 {
		d := first.AddDate(0, i, 0)
		n := counts[d.Format(time.DateOnly)]
		if n == nil || *n < 0 || *n > maxJSONCount {
			return Season{}
		}
		if i > 0 {
			rising = rising || *n > previous
			falling = falling || *n < previous
		}
		previous = *n
		years[i/12][d.Month()-1] = *n
		totals[i/12] += *n
		if i%12 < 6 && *n > 0 {
			firstHalfActive[i/12]++
		}
	}
	// Require at least five observations per month on average in both
	// years. A one-directional trend has no recurring reversal.
	const minAnnualVolume = 60
	if totals[0] < minAnnualVolume || totals[1] < minAnnualVolume {
		return Season{}
	}

	// A late launch can look like a peak against months of zero demand.
	// Retain narrow annual events with a similarly quiet first half.
	if firstHalfActive[0] == 0 && firstHalfActive[1] >= 3 {
		return Season{}
	}

	// Compare exact ratios before rounding. Calendar order breaks ties.
	best := new(big.Rat)
	var month int64
	for m := range 12 {
		ratio := big.NewRat(12*years[0][m], totals[0])
		if other := big.NewRat(12*years[1][m], totals[1]); other.Cmp(ratio) < 0 {
			ratio = other
		}
		if ratio.Cmp(best) > 0 {
			best, month = ratio, int64(m+1)
		}
	}
	index, _ := best.Float64()
	result := Season{SeasonIndex: &index}
	if best.Cmp(big.NewRat(3, 2)) >= 0 && rising && falling {
		result.PeakMonth = &month
	}
	return result
}
