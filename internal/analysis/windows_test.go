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
