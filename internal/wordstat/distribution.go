package wordstat

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

type RegionRow struct {
	RegionID      string   `json:"region_id"`
	Label         string   `json:"label"`
	Count30D      int64    `json:"count_30d"`
	Share         *float64 `json:"share"`
	AffinityIndex *float64 `json:"affinity_index"`
}

type distributionLookup func() ([]RegionRow, *provider.Failure)

// GetRegionsDistribution shares read-only results within a call. The provider
// selects the level globally, so country filtering must precede the local limit.
func (c *Call) GetRegionsDistribution(phrase, match, device, level string, limit int) ([]RegionRow, *provider.Failure) {
	expr, issue := Expression(phrase, match, "")
	if issue != nil {
		return nil, &provider.Failure{Code: issue.Code}
	}
	if !validDevice(device) || limit < 1 || limit > 2000 || (level != "cities" && level != "regions" && level != "all") {
		return nil, &provider.Failure{Code: model.InvalidArgument}
	}
	scope := model.Scope{Device: device, Match: match, Period: "rolling_30d"}
	key := model.RequestKey{CandidateKey: scope.Key(phrase), Method: "regions", Level: level}
	lookup := sync.OnceValues(func() ([]RegionRow, *provider.Failure) {
		market, fail := c.Resolve()
		if fail != nil {
			return nil, fail
		}
		payload, _ := json.Marshal(map[string]any{
			"folderId": c.folder, "phrase": expr, "devices": []string{"DEVICE_" + strings.ToUpper(device)}, "region": "REGION_" + strings.ToUpper(level),
		})
		data, fail := c.send(budget.Distribution, payload)
		if fail != nil {
			return nil, fail
		}
		return parseDistribution(data, market)
	})
	shared, _ := c.distributions.LoadOrStore(key, distributionLookup(lookup))
	rows, fail := shared.(distributionLookup)()
	n := min(limit, len(rows))
	return rows[:n:n], fail
}

func regionMetric(raw *json.Number) (*float64, bool) {
	if raw == nil {
		return nil, true
	}
	v, err := raw.Float64()
	return &v, err == nil && v >= 0
}

func parseDistribution(data []byte, market *Market) ([]RegionRow, *provider.Failure) {
	var raw struct {
		Results []struct {
			Region, Count        string
			Share, AffinityIndex *json.Number
		}
	}
	invalid := &provider.Failure{Code: model.InvalidProviderData}
	if json.Unmarshal(data, &raw) != nil || raw.Results == nil {
		return nil, invalid
	}
	rows := make([]RegionRow, 0)
	for _, r := range raw.Results {
		if strings.TrimSpace(r.Region) == "" {
			return nil, invalid
		}
		label, inside := market.Descendant(r.Region)
		if !inside {
			continue
		}
		count, ok := parseCount(r.Count)
		share, validShare := regionMetric(r.Share)
		affinity, validAffinity := regionMetric(r.AffinityIndex)
		if !ok || !validShare || (share != nil && *share > 1) || !validAffinity {
			return nil, invalid
		}
		rows = append(rows, RegionRow{RegionID: r.Region, Label: label, Count30D: count, Share: share, AffinityIndex: affinity})
	}
	slices.SortFunc(rows, func(a, b RegionRow) int {
		return cmp.Or(cmp.Compare(b.Count30D, a.Count30D), cmp.Compare(a.RegionID, b.RegionID))
	})
	return rows, nil
}
