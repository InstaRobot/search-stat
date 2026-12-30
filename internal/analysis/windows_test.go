package analysis

import (
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/model"
)

func monthPoint(date string, count int64) model.Point {
	return model.Point{Date: date, Count: &count}
}

func checkNumber[T int64 | float64](t *testing.T, got *T, want T) {
	t.Helper()
	if got == nil {
		t.Fatalf("missing number, want %v", want)
	}
	if *got != want {
		t.Errorf("got %v, want %v", *got, want)
	}
}

func TestDemandWindows(t *testing.T) {
	w, issue := NewWindows(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC), 3)
	if issue != nil {
		t.Fatal(issue)
	}
	if w.Recent != (Period{"2026-09-01", "2026-11-30"}) || w.Previous != (Period{"2026-06-01", "2026-08-31"}) || w.YearAgo != (Period{"2025-09-01", "2025-11-30"}) {
		t.Fatal(w)
	}
	points := []model.Point{monthPoint("2026-12-01", 99999)}
	for _, m := range []string{"11", "09", "10"} {
		points = append(points, monthPoint("2026-"+m+"-01", 1500), monthPoint("2025-"+m+"-01", 750))
	}
	for _, m := range []string{"06", "07", "08"} {
		points = append(points, monthPoint("2026-"+m+"-01", 1000))
	}
	c := w.Compare(points)
	checkNumber(t, c.Recent, 4500)
	checkNumber(t, c.Previous, 3000)
	checkNumber(t, c.YearAgo, 2250)
	checkNumber(t, c.ChangePct, 50)
	checkNumber(t, c.YoYPct, 100)
	checkNumber(t, c.DeltaPrevious, 1500)
	checkNumber(t, c.DeltaYear, 2250)
	if c.PreviousReason != "" || c.YearReason != "" {
		t.Fatal(c)
	}
	points[1].Count = nil
	c = w.Compare(points)
	if c.Recent != nil || c.ChangePct != nil || c.YoYPct != nil || c.DeltaPrevious != nil || c.DeltaYear != nil || c.PreviousReason != model.MissingPeriod || c.YearReason != model.MissingPeriod {
		t.Fatal(c)
	}
	checkNumber(t, c.Previous, 3000)
	checkNumber(t, c.YearAgo, 2250)
}

func TestUnknownBaseGrowth(t *testing.T) {
	w, issue := NewWindows(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC), 3)
	if issue != nil {
		t.Fatal(issue)
	}
	month := func(date string, count int64) model.Point {
		if count < 0 { // Wordstat sent the date without a count.
			return model.Point{Date: date}
		}
		return monthPoint(date, count)
	}
	const gap = -1
	for _, tc := range []struct {
		name                      string
		yearAgo, previous, recent [3]int64
		want                      *int64
	}{
		{"live: mcp сервер для ии", [3]int64{gap, gap, gap}, [3]int64{30, 68, 42}, [3]int64{108, 154, 330}, new(int64(452))},
		{"known part of the previous window", [3]int64{gap, gap, gap}, [3]int64{gap, gap, 181}, [3]int64{2150, 2938, 1848}, new(int64(6755))},
		{"no earlier counts", [3]int64{gap, gap, gap}, [3]int64{gap, gap, gap}, [3]int64{36, 638, 464}, new(int64(1138))},
		{"fading", [3]int64{gap, gap, gap}, [3]int64{gap, 925, 1035}, [3]int64{840, 391, 96}, nil},
		{"flat", [3]int64{gap, gap, gap}, [3]int64{10, 10, 10}, [3]int64{10, 10, 10}, nil},
		{"partly known year ago", [3]int64{gap, 30, 35}, [3]int64{260, 241, 253}, [3]int64{459, 973, 1151}, nil},
		{"measured zero", [3]int64{0, 0, 0}, [3]int64{0, 0, 0}, [3]int64{10, 10, 10}, nil},
		{"incomplete recent window", [3]int64{gap, gap, gap}, [3]int64{1, 1, 1}, [3]int64{gap, 500, 500}, nil},
	} {
		var points []model.Point
		for i, m := range []string{"09", "10", "11"} {
			points = append(points, month("2025-"+m+"-01", tc.yearAgo[i]), month("2026-"+m+"-01", tc.recent[i]))
		}
		for i, m := range []string{"06", "07", "08"} {
			points = append(points, month("2026-"+m+"-01", tc.previous[i]))
		}
		c := w.Compare(points)
		got := c.UnknownBaseDelta
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
		var known int64
		months := 0
		for _, count := range tc.previous {
			if count != gap {
				known += count
				months++
			}
		}
		if c.PreviousKnownMonths != months || (c.PreviousKnown == nil) != (months == 0) || months > 0 && *c.PreviousKnown != known {
			t.Errorf("%s: known part of the previous window: %v in %d months", tc.name, c.PreviousKnown, c.PreviousKnownMonths)
		}
	}
}

func TestIndependentBases(t *testing.T) {
	now := time.Date(2024, 4, 1, 1, 0, 0, 0, time.FixedZone("east", 2*3600))
	w, issue := NewWindows(now, 1)
	if issue != nil || w.Recent != (Period{"2024-02-01", "2024-02-29"}) {
		t.Fatal(w, issue)
	}
	points := []model.Point{monthPoint("2024-02-01", 2), monthPoint("2024-01-01", 0)}
	c := w.Compare(points)
	checkNumber(t, c.DeltaPrevious, 2)
	if c.PreviousReason != model.ZeroBase || c.ChangePct != nil || c.YearReason != model.MissingPeriod || c.YearAgo != nil || c.DeltaYear != nil || c.YoYPct != nil {
		t.Fatal(c)
	}
	c = w.Compare([]model.Point{points[0], monthPoint("2023-02-01", 3)})
	checkNumber(t, c.DeltaYear, -1)
	checkNumber(t, c.YoYPct, -100.0/3)
	if c.PreviousReason != model.MissingPeriod || c.YearReason != "" {
		t.Fatal(c)
	}
}

func TestWindowLimits(t *testing.T) {
	now := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	for _, n := range []int{-1, 0, 7} {
		if _, issue := NewWindows(now, n); issue == nil || issue.Code != model.InvalidArgument {
			t.Fatal(n, issue)
		}
	}
	w, issue := NewWindows(now, 6)
	if issue != nil || w.Previous != (Period{"2025-01-01", "2025-06-30"}) {
		t.Fatal(w, issue)
	}
	const maxJSON = 1<<53 - 1
	points := []model.Point{
		monthPoint("2025-07-01", maxJSON-1), monthPoint("2025-08-01", 1),
		monthPoint("2025-09-01", 0), monthPoint("2025-10-01", 0),
		monthPoint("2025-11-01", 0), monthPoint("2025-12-01", 0),
	}
	checkNumber(t, w.Compare(points).Recent, maxJSON)
	points[0].Count = new(int64(maxJSON))
	if c := w.Compare(points); c.Recent != nil || c.PreviousReason != model.InvalidProviderData {
		t.Fatal(c)
	}
}
