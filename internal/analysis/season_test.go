package analysis

import (
	"math"
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/model"
)

func seasonHistory() (Windows, []model.Point) {
	end := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	w, _ := NewWindows(end, 3)
	points := make([]model.Point, 24)
	for i := range points {
		points[i] = monthPoint(end.AddDate(0, i-24, 0).Format(time.DateOnly), 100)
	}
	return w, points
}

func TestSeasonNeedsRecurringEvidence(t *testing.T) {
	w, p := seasonHistory()
	for _, factor := range []float64{1.09, 0.92} {
		for i, pt := range p {
			*pt.Count = int64(math.Round(300 * math.Pow(factor, float64(i))))
		}
		if w.Season(p).PeakMonth != nil {
			t.Errorf("monotonic trend %v", factor)
		}
	}
	for i, pt := range p {
		*pt.Count = 3
		if i%12 == 0 {
			*pt.Count = 7
		}
	}
	if w.Season(p).PeakMonth != nil {
		t.Error("tiny base")
	}
	for _, pt := range p {
		*pt.Count *= 30
	}
	checkNumber(t, w.Season(p).PeakMonth, 12)
}

// One dip in steady growth or one bump in a decline is not a season. The
// month nearest the end of the trend must not pass for a recurring peak.
func TestNoisyTrendIsNotASeason(t *testing.T) {
	for _, tc := range []struct{ base, factor, bump float64 }{{1000, 1.09, 0.91}, {10000, 0.92, 1.09}} {
		for end := time.Month(1); end <= 12; end++ {
			now := time.Date(2026, end+1, 1, 0, 0, 0, 0, time.UTC)
			w, _ := NewWindows(now, 3)
			var points []model.Point
			for i := range 24 {
				n := tc.base * math.Pow(tc.factor, float64(i))
				if i == 6 {
					n *= tc.bump
				}
				points = append(points, monthPoint(now.AddDate(0, i-24, 0).Format(time.DateOnly), int64(math.Round(n))))
			}
			if s := w.Season(points); s.PeakMonth != nil || s.SeasonIndex == nil {
				t.Errorf("trend x%v ending in %s: %+v", tc.factor, end, s)
			}
		}
	}
}

func TestSeasonSurvivesTrend(t *testing.T) {
	for _, factor := range []float64{1.05, 0.95} {
		w, p := seasonHistory()
		for i, pt := range p {
			n := 1000 * math.Pow(factor, float64(i))
			if i%12 == 7 {
				n *= 2
			}
			*pt.Count = int64(math.Round(n))
		}
		checkNumber(t, w.Season(p).PeakMonth, 7)
	}
}

func TestLateLaunchIsNotASeason(t *testing.T) {
	w, p := seasonHistory()
	for _, pt := range p[:11] {
		*pt.Count = 0
	}
	*p[23].Count = 300
	if s := w.Season(p); s.PeakMonth != nil || s.SeasonIndex != nil {
		t.Fatal(s)
	}
	// A narrow annual event with the same inactive months is still seasonal.
	for _, pt := range p[12:23] {
		*pt.Count = 0
	}
	checkNumber(t, w.Season(p).PeakMonth, 11)
}

func TestRecurringJuly(t *testing.T) {
	w, p := seasonHistory()
	*p[7].Count = 200
	single := w.Season(p)
	checkNumber(t, single.SeasonIndex, 1)
	if single.PeakMonth != nil {
		t.Fatal(single)
	}
	*p[19].Count = 200
	p = append(p, monthPoint("2026-12-01", 9999), monthPoint("2024-11-01", 9999))
	p[0], p[19] = p[19], p[0]
	repeated := w.Season(p)
	checkNumber(t, repeated.SeasonIndex, 24.0/13)
	checkNumber(t, repeated.PeakMonth, 7)
}

func TestSeasonThresholdAndTie(t *testing.T) {
	w, p := seasonHistory()
	// December comes first in each window, but January wins a calendar tie.
	for _, offset := range []int{0, 12} {
		*p[offset].Count = 150
		*p[offset+1].Count = 150
		*p[offset+2].Count = 0
	}
	s := w.Season(p)
	checkNumber(t, s.SeasonIndex, 1.5)
	checkNumber(t, s.PeakMonth, 1)
	*p[12].Count = 151
	*p[13].Count = 151
	*p[14].Count = 10
	s = w.Season(p)
	checkNumber(t, s.SeasonIndex, 151.0/101)
	if s.PeakMonth != nil {
		t.Fatal(s)
	}
}

func TestUnknownSeason(t *testing.T) {
	w, p := seasonHistory()
	unknown := func(points []model.Point) {
		t.Helper()
		if s := w.Season(points); s.PeakMonth != nil || s.SeasonIndex != nil {
			t.Fatal(s)
		}
	}
	unknown(p[1:])
	p[5].Count = nil
	unknown(p)
	p[5] = p[6]
	unknown(p)
	w, p = seasonHistory()
	for _, point := range p[12:] {
		*point.Count = 0
	}
	unknown(p)
}

func TestSeasonThresholdLargeCounts(t *testing.T) {
	w, points := seasonHistory()
	for i, p := range points {
		*p.Count = 7 << 47
		if i%12 == 7 {
			*p.Count = 11 << 47
		}
	}
	// July is exactly one eighth of each year's total.
	checkNumber(t, w.Season(points).PeakMonth, 7)
	*points[23].Count++
	if got := w.Season(points); got.PeakMonth != nil || got.SeasonIndex == nil {
		t.Fatalf("one year below threshold: %+v", got)
	}
}
