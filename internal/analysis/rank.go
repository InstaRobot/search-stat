package analysis

import (
	"cmp"
	"math"
	"slices"

	"github.com/InstaRobot/search-stat/internal/model"
)

type RankInput struct {
	*model.Candidate
	Changes
	Season
	HistoryReason model.Code
}

// RankOptions uses validated request values. Supply 0.5 for an omitted weight.
// Leave ResultLimit zero to obtain the full order during exploration.
type RankOptions struct {
	MinVolume    int64
	MinGrowthPct float64
	Compare      string
	VolumeWeight float64
	ResultLimit  int
}

type Assessment struct {
	Score   *float64
	Reasons []string
}

func (r RankInput) comparison(compare string) (*float64, *int64) {
	if compare == "year_ago" {
		return r.YoYPct, r.DeltaYear
	}
	return r.ChangePct, r.DeltaPrevious
}

// Rank keeps all assessments, including candidates outside the returned lists.
// Reasons describe eligibility before truncation. The input order is preserved.
func Rank(rows []RankInput, opts RankOptions) (map[string][]string, map[string]Assessment) {
	details := make(map[string]Assessment, len(rows))
	var popular, growing, emerging, possiblyNew, seasonal, overall []RankInput
	var maxCount int64
	for _, r := range rows {
		reasons := []string{}
		for _, code := range []model.Code{r.CountReason, r.HistoryReason, r.PreviousReason, r.YearReason} {
			if code != "" && !slices.Contains(reasons, string(code)) {
				reasons = append(reasons, string(code))
			}
		}
		switch {
		case r.Count30D == nil:
			reasons = append(reasons, "missing_volume")
		case *r.Count30D < opts.MinVolume:
			reasons = append(reasons, "below_min_volume")
		default:
			popular = append(popular, r)
			reasons = append(reasons, "popular")
			pct, delta := r.comparison(opts.Compare)
			if pct != nil || opts.VolumeWeight == 1 {
				overall = append(overall, r)
				maxCount = max(maxCount, *r.Count30D)
			}
			// Missing history cannot establish a small base. For a nonzero
			// base require at least a doubling as well as recent growth.
			if r.YearAgo != nil && *r.YearAgo <= 5 && r.DeltaPrevious != nil && *r.DeltaPrevious > 0 &&
				(*r.YearAgo == 0 || r.DeltaYear != nil && *r.DeltaYear >= *r.YearAgo) {
				emerging = append(emerging, r)
				reasons = append(reasons, "emerging")
			}
			// Keep an unreported base apart from a measured one. Disputed
			// observations are also absent, but do not suggest a new topic.
			if r.UnknownBaseDelta != nil && r.HistoryReason != model.InvalidProviderData {
				possiblyNew = append(possiblyNew, r)
				reasons = append(reasons, "possibly_new")
				if r.DeltaPrevious == nil {
					// A missing month could hold more demand than the gain.
					reasons = append(reasons, "growth_unconfirmed")
				}
			}
			if r.ChangePct != nil && r.YoYPct != nil && delta != nil {
				growth := min(*r.ChangePct, *r.YoYPct)
				if growth > 0 && growth >= opts.MinGrowthPct {
					growing = append(growing, r)
					reasons = append(reasons, "growing")
				} else if growth > 0 {
					reasons = append(reasons, "below_min_growth_pct")
				}
			}
			if r.PeakMonth != nil && r.SeasonIndex != nil {
				seasonal = append(seasonal, r)
				reasons = append(reasons, "seasonal")
			}
		}
		details[r.ID] = Assessment{Reasons: reasons}
	}

	denominator := math.Log1p(float64(maxCount))
	for _, r := range overall {
		var volume float64
		if denominator > 0 {
			volume = math.Log1p(float64(*r.Count30D)) / denominator
		}
		pct, _ := r.comparison(opts.Compare)
		d := details[r.ID]
		base := r.Previous
		if opts.Compare == "year_ago" {
			base = r.YearAgo
		} else if opts.VolumeWeight < 1 && r.PeakMonth != nil && r.YearAgo != nil && r.YoYPct != nil && pct != nil && *pct > *r.YoYPct {
			// Cap the bonus for a recurring peak at growth vs the same season.
			pct, base = r.YoYPct, r.YearAgo
			d.Reasons = append(d.Reasons, "seasonal_yoy")
		}
		// Squared demand ratios give reciprocal changes complementary
		// scores (doubling 0.8, halving 0.2) without clipping at +100%.
		var growth float64
		if pct != nil {
			ratio := 1 + *pct/100
			growth = ratio * ratio / (1 + ratio*ratio)
			const reliableBase = 20
			if opts.VolumeWeight < 1 && base != nil && *base > 0 && *base < reliableBase {
				growth = 0.5 + (growth-0.5)*float64(*base)/reliableBase
				d.Reasons = append(d.Reasons, "small_base")
			}
		}
		score := 100 * (opts.VolumeWeight*volume + (1-opts.VolumeWeight)*growth)
		d.Score = &score
		details[r.ID] = d
	}

	return map[string][]string{
		"popular":      orderedIDs(popular, opts.ResultLimit, func(r RankInput) int64 { return *r.Count30D }),
		"growing":      orderedIDs(growing, opts.ResultLimit, func(r RankInput) int64 { _, delta := r.comparison(opts.Compare); return *delta }),
		"emerging":     orderedIDs(emerging, opts.ResultLimit, func(r RankInput) int64 { return *r.DeltaPrevious }),
		"possibly_new": orderedIDs(possiblyNew, opts.ResultLimit, func(r RankInput) int64 { return *r.UnknownBaseDelta }),
		"seasonal":     orderedIDs(seasonal, opts.ResultLimit, func(r RankInput) float64 { return *r.SeasonIndex }),
		"overall":      orderedIDs(overall, opts.ResultLimit, func(r RankInput) float64 { return *details[r.ID].Score }),
	}, details
}

// CompareVolume orders rows with known counts, breaking ties by normalized phrase.
func CompareVolume(a, b RankInput) int {
	return cmp.Or(cmp.Compare(*b.Count30D, *a.Count30D), cmp.Compare(a.Key.Phrase, b.Key.Phrase))
}

func orderedIDs[T int64 | float64](rows []RankInput, limit int, metric func(RankInput) T) []string {
	slices.SortFunc(rows, func(a, b RankInput) int {
		if order := cmp.Compare(metric(b), metric(a)); order != 0 {
			return order
		}
		return CompareVolume(a, b)
	})
	if limit > 0 && limit < len(rows) {
		rows = rows[:limit]
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return ids
}
