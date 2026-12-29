package analysis

import (
	"math"
	"slices"
	"testing"

	"github.com/InstaRobot/search-stat/internal/model"
)

func rankRow(id string, count int64, prev, year float64, dp, dy int64) RankInput {
	return RankInput{
		Candidate: &model.Candidate{ID: id, Key: model.Scope{}.Key(id), Count30D: &count},
		Changes:   Changes{ChangePct: &prev, YoYPct: &year, DeltaPrevious: &dp, DeltaYear: &dy},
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
	checkNumber(t, detail["a"].Score, 50.0)
	if math.Abs(*detail["b"].Score-64.76484845748969) > 1e-10 || !slices.Equal(detail["b"].Reasons, []string{"popular", "growing"}) {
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
		checkNumber(t, d["a"].Score, 100*(1-weight))
		if !slices.Equal(lists["overall"], []string{"a"}) || !slices.Equal(lists["popular"], []string{"b", "a"}) || d["b"].Score != nil || !slices.Contains(d["b"].Reasons, "zero_base") || d["c"].Score != nil {
			t.Fatal(lists, d)
		}
	}
	a.Count30D = new(int64(1))
	_, d := Rank([]RankInput{a, b}, RankOptions{VolumeWeight: 1, MinVolume: 1})
	checkNumber(t, d["a"].Score, 100.0)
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
