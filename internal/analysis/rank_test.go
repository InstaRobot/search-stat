package analysis

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/model"
)

func rankRow(id string, count int64, prev, year float64, dp, dy int64) RankInput {
	return RankInput{
		Candidate: &model.Candidate{ID: id, Key: model.Scope{}.Key(id), Count30D: &count},
		Changes:   Changes{ChangePct: &prev, YoYPct: &year, DeltaPrevious: &dp, DeltaYear: &dy},
	}
}

func TestEmergingFromSmallBase(t *testing.T) {
	rows := []RankInput{}
	for i, n := range []int64{1, 5, 6, 0} {
		r := rankRow(string(rune('a'+i)), 500, 0, 0, 500, 500-n)
		r.YearAgo, r.Previous, r.Recent = new(n), new(int64(0)), new(int64(500))
		r.ChangePct = nil
		if i == 3 {
			r.YearAgo = nil
		}
		rows = append(rows, r)
	}
	ranks, _ := Rank(rows, RankOptions{Compare: "previous", VolumeWeight: 0.5})
	if !slices.Equal(ranks["emerging"], []string{"a", "b"}) || len(ranks["growing"]) > 0 {
		t.Fatal(ranks)
	}
}
func TestPossiblyNewIsSeparate(t *testing.T) {
	unknown := func(id string, count, delta int64) RankInput {
		r := rankRow(id, count, 0, 0, 0, 0)
		r.Changes = Changes{Recent: new(delta), UnknownBaseDelta: &delta, YearReason: model.MissingPeriod}
		r.HistoryReason = model.MissingPeriod
		return r
	}
	known := rankRow("known", 500, 0, 0, 500, 500)
	known.YearAgo, known.ChangePct, known.YoYPct = new(int64(0)), nil, nil
	disputed := unknown("disputed", 500, 9000)
	disputed.HistoryReason = model.InvalidProviderData
	rows := []RankInput{unknown("small", 900, 50), known, unknown("big", 100, 700), unknown("rare", 1, 800), disputed}
	lists, details := Rank(rows, RankOptions{Compare: "previous", VolumeWeight: 0.5, MinVolume: 10})
	if !slices.Equal(lists["possibly_new"], []string{"big", "small"}) || !slices.Equal(lists["emerging"], []string{"known"}) || len(lists["growing"]) != 0 {
		t.Fatal(lists)
	}
	if !slices.Contains(details["big"].Reasons, "possibly_new") || slices.Contains(details["known"].Reasons, "possibly_new") || slices.Contains(details["disputed"].Reasons, "possibly_new") {
		t.Fatal(details)
	}
}

func TestPossiblyNewMarksUnconfirmedGrowth(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	w, _ := NewWindows(now, 3)
	row := func(id string, previous ...int64) RankInput {
		var points []model.Point
		for i := range 3 {
			points = append(points, monthPoint(now.AddDate(0, i-3, 0).Format(time.DateOnly), 40))
			if i < len(previous) {
				points = append(points, monthPoint(now.AddDate(0, i-6, 0).Format(time.DateOnly), previous[i]))
			}
		}
		r := rankRow(id, 100, 0, 0, 0, 0)
		r.Changes = w.Compare(points)
		return r
	}
	rows := []RankInput{row("doubled", 20, 20, 20), row("from zero", 0, 0, 0), row("one month missing", 50, 40), row("nothing known")}
	lists, details := Rank(rows, RankOptions{Compare: "previous", VolumeWeight: 0.5})
	if len(lists["possibly_new"]) != len(rows) {
		t.Fatal(lists)
	}
	for i, r := range rows {
		if got := slices.Contains(details[r.ID].Reasons, "growth_unconfirmed"); got != (i >= 2) {
			t.Errorf("%s: %v", r.ID, details[r.ID].Reasons)
		}
	}
}

func TestOverallAvoidsSeasonAndTinyBaseBonus(t *testing.T) {
	seasonal := rankRow("season", 1000, 9900, 0, 9900, 0)
	seasonal.Season = Season{PeakMonth: new(int64(12)), SeasonIndex: new(6.)}
	seasonal.Previous, seasonal.YearAgo = new(int64(100)), new(int64(10000))
	tiny := rankRow("tiny", 10, 900, 900, 9, 9)
	tiny.Previous, tiny.YearAgo = new(int64(1)), new(int64(1))
	stable := rankRow("stable", 1000, 0, 0, 0, 0)
	huge := rankRow("huge", 1000000000, 0, 0, 0, 0)
	_, d := Rank([]RankInput{seasonal, tiny, stable, huge}, RankOptions{Compare: "previous", VolumeWeight: 0.5})
	if *d["season"].Score > *d["stable"].Score || *d["tiny"].Score >= *d["stable"].Score || !slices.Contains(d["season"].Reasons, "seasonal_yoy") || !slices.Contains(d["tiny"].Reasons, "small_base") {
		t.Fatal(d)
	}
}
func TestRankExample(t *testing.T) {
	a := rankRow("a", 12400, -20, 0, -9000, 0)
	b := rankRow("b", 1800, 50, 100, 1500, 2250)
	rows := []RankInput{a, b}
	opts := RankOptions{VolumeWeight: 0.5}
	lists, detail := Rank(rows, opts)
	if !slices.Equal(lists["popular"], []string{"a", "b"}) || !slices.Equal(lists["growing"], []string{"b"}) || !slices.Equal(lists["overall"], []string{"b", "a"}) || lists["seasonal"] == nil || len(lists["seasonal"]) != 0 {
		t.Fatal(lists)
	}
	checkNumber(t, detail["a"].Score, 69.51219512195122)
	if math.Abs(*detail["b"].Score-74.3802330728743) > 1e-10 || !slices.Equal(detail["b"].Reasons, []string{"popular", "growing"}) {
		t.Fatal(detail)
	}
	rows[1].Season = Season{PeakMonth: new(int64(7)), SeasonIndex: new(2.0)}
	opts.MinVolume = 2000
	lists, detail = Rank(rows, opts)
	for k, ids := range lists {
		if slices.Contains(ids, "b") {
			t.Fatal(k, ids)
		}
	}
	if detail["b"].Score != nil || !slices.Contains(detail["b"].Reasons, "below_min_volume") {
		t.Fatal(detail)
	}
}

func TestRankWeightsAndMissingData(t *testing.T) {
	a := rankRow("a", 0, 150, 20, 3, 1)
	b := rankRow("b", 100, 0, 20, 3, 1)
	b.ChangePct = nil
	b.PreviousReason = model.ZeroBase
	c := rankRow("c", 1, 10, 20, 3, 1)
	c.Count30D = nil
	for _, weight := range []float64{0, 1} {
		lists, d := Rank([]RankInput{a, b, c}, RankOptions{VolumeWeight: weight})
		if weight == 1 {
			if !slices.Equal(lists["overall"], []string{"b", "a"}) {
				t.Fatal(lists)
			}
			checkNumber(t, d["b"].Score, 100)
			checkNumber(t, d["a"].Score, 0)
			continue
		}
		if math.Abs(*d["a"].Score-100*6.25/7.25) > 1e-10 {
			t.Fatal(*d["a"].Score)
		}
		if !slices.Equal(lists["overall"], []string{"a"}) || !slices.Equal(lists["popular"], []string{"b", "a"}) || d["b"].Score != nil || !slices.Contains(d["b"].Reasons, "zero_base") || d["c"].Score != nil {
			t.Fatal(lists, d)
		}
	}
	a.Count30D = new(int64(1))
	_, d := Rank([]RankInput{a, b}, RankOptions{VolumeWeight: 1, MinVolume: 1})
	if math.Abs(*d["a"].Score-100*math.Log1p(1)/math.Log1p(100)) > 1e-10 {
		t.Fatal(*d["a"].Score)
	}
}

func TestExtremeGrowthAndEmerging(t *testing.T) {
	fresh := rankRow("fresh", 100, 25, 0, 20, 100)
	fresh.YoYPct = nil
	fresh.YearReason = model.ZeroBase
	fresh.YearAgo = new(int64(0))
	missing := rankRow("missing", 100, 25, 0, 20, 100)
	missing.YoYPct = nil
	missing.YearReason = model.MissingPeriod
	falling := rankRow("falling", 100, -20, 0, -25, 100)
	falling.YoYPct = nil
	falling.YearReason = model.ZeroBase
	falling.YearAgo = new(int64(0))
	lists, details := Rank([]RankInput{fresh, missing, falling}, RankOptions{Compare: "year_ago"})
	if !slices.Equal(lists["emerging"], []string{"fresh"}) || len(lists["growing"]) != 0 || details["fresh"].Score != nil || !slices.Contains(details["fresh"].Reasons, "emerging") {
		t.Fatal(lists, details)
	}
	rows := []RankInput{rankRow("a", 10, -99, 1, -99, 1), rankRow("b", 10, -1, 1, -1, 1), rankRow("c", 10, 100, 1, 100, 1), rankRow("d", 10, 5000, 1, 5000, 1)}
	lists, _ = Rank(rows, RankOptions{})
	if !slices.Equal(lists["overall"], []string{"d", "c", "b", "a"}) {
		t.Fatal(lists)
	}
}

func TestRankIndependentOrder(t *testing.T) {
	a := rankRow("z", 5, 10, 20, 100, 2)
	b := rankRow("b", 5, 10.001, 10, 90, 3)
	c := rankRow("c", 6, 9, 30, 200, 4)
	a.Season = Season{PeakMonth: new(int64(1)), SeasonIndex: new(1.5)}
	b.Season = a.Season
	c.Season = Season{SeasonIndex: new(1.49)}
	rows := []RankInput{a, b, c}
	opts := RankOptions{MinGrowthPct: 10}
	lists, _ := Rank(rows, opts)
	if !slices.Equal(lists["growing"], []string{"z", "b"}) || !slices.Equal(lists["seasonal"], []string{"b", "z"}) || !slices.Equal(lists["popular"], []string{"c", "b", "z"}) {
		t.Fatal(lists)
	}
	opts.ResultLimit = 1
	a.Key.Phrase = "a"
	lists, _ = Rank(rows, opts)
	if !slices.Equal(lists["overall"], []string{"b"}) || !slices.Equal(lists["seasonal"], []string{"z"}) {
		t.Fatal(lists)
	}
	opts.Compare = "year_ago"
	lists, _ = Rank(rows, opts)
	if !slices.Equal(lists["growing"], []string{"b"}) || !slices.Equal(lists["overall"], []string{"c"}) {
		t.Fatal(lists)
	}
}
