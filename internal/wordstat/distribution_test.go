package wordstat

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

func TestDistribution(t *testing.T) {
	r, cfg := fixture(t)
	c := NewCall(t.Context(), r, budget.New(nil, 5), cfg, "RU")
	data, err := os.ReadFile("testdata/regions.json")
	if err != nil {
		t.Fatal(err)
	}
	c.send = func(m budget.Method, p []byte) ([]byte, *provider.Failure) {
		_, fail := r.Wordstat(t.Context(), nil, m, p)
		if m == budget.Tree {
			return r.tree, fail
		}
		if m != budget.Distribution {
			t.Fatal(m)
		}
		var req map[string]any
		if json.Unmarshal(p, &req) != nil || len(req) != 4 || req["folderId"] != "demo" || req["phrase"] != "test" || req["devices"].([]any)[0] != "DEVICE_PHONE" {
			t.Fatal(string(p))
		}
		switch req["region"] {
		case "REGION_CITIES":
			return []byte(`{"results":[{"region":"457","count":"900"},{"region":"125","count":"21","share":"0.02","affinityIndex":"1.7"}]}`), nil
		case "REGION_ALL":
			return data, nil
		default:
			t.Fatal(string(p))
			return nil, nil
		}
	}
	cities, f := c.GetRegionsDistribution("test", "broad", "phone", "cities", 1)
	if f != nil || len(cities) != 1 || cities[0].RegionID != "125" || cities[0].Label != "Город" || *cities[0].Count30D != 21 || *cities[0].Share != 0.02 || *cities[0].AffinityIndex != 1.7 {
		t.Fatal(cities, f)
	}
	for _, limit := range []int{1, 2} {
		rows, f := c.GetRegionsDistribution("test", "broad", "phone", "all", limit)
		if f != nil || len(rows) != limit || rows[0].RegionID != "124" || *rows[0].Count30D != 80 || rows[0].Share != nil || rows[0].AffinityIndex != nil || limit == 2 && (*rows[1].Count30D != 21 || *rows[1].AffinityIndex != 170) {
			t.Fatal(rows, f)
		}
	}
	if !slices.Equal(r.methods, []budget.Method{budget.Tree, budget.Distribution, budget.Distribution}) {
		t.Fatal(r.methods)
	}
}

// Wordstat compares a region with all its regions, not with the country.
func TestRegionAgainstCountry(t *testing.T) {
	market := &Market{id: "225", labels: map[string]string{"26": "Юг"}}
	for _, tc := range []struct {
		country string
		want    *float64
	}{
		{`{"region":"225","count":"900","share":0.009,"affinityIndex":90}`, new(105.56)},
		{`{"region":"225","count":"900","share":0}`, nil},
		{`{"region":"225","count":"900"}`, nil},
		{`{"region":"180","count":"9","share":0.009}`, nil}, // Another country.
	} {
		rows, fail := parseDistribution([]byte(`{"results":[`+tc.country+`,{"region":"26","count":"95","share":0.0095,"affinityIndex":95}]}`), market)
		if fail != nil || len(rows) != 1 || *rows[0].AffinityIndex != 95 {
			t.Fatal(rows, fail)
		}
		got := rows[0].CountryIndex
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Errorf("%s: %v", tc.country, got)
		}
	}
}

func TestDistributionValidation(t *testing.T) {
	r, cfg := fixture(t)
	c := NewCall(t.Context(), r, nil, cfg, "RU")
	for _, tc := range []struct {
		phrase, device, level string
		limit                 int
	}{{"", "all", "cities", 1}, {"x", "bad", "cities", 1}, {"x", "all", "bad", 1}, {"x", "all", "all", 0}, {"x", "all", "regions", 2001}} {
		if _, f := c.GetRegionsDistribution(tc.phrase, "broad", tc.device, tc.level, tc.limit); f == nil || f.Code != model.InvalidArgument {
			t.Fatal(tc, f)
		}
	}
	if len(r.methods) != 0 {
		t.Fatal(r.methods)
	}
	r.fail = &provider.Failure{Code: model.ProviderDenied}
	if _, f := c.GetRegionsDistribution("x", "broad", "all", "regions", 50); f != r.fail || len(r.methods) != 1 {
		t.Fatal(f, r.methods)
	}
}

func TestDistributionRows(t *testing.T) {
	market := &Market{labels: map[string]string{"1": "A", "2": "B"}}
	for _, raw := range []string{`null`, `{"results":[{}]}`, `{"results":[{"region":"1","count":"-1"}]}`, `{"results":[{"region":"1","count":"1","share":"101"}]}`, `{"results":[{"region":"1","count":"1","affinityIndex":"1e999"}]}`} {
		if _, f := parseDistribution([]byte(raw), market); f == nil || f.Code != model.InvalidProviderData {
			t.Fatal(raw, f)
		}
	}
	rows, f := parseDistribution([]byte(`{"results":[{"region":"2","count":"0"},{"region":"1","count":"0","share":"0","affinityIndex":"0"}]}`), market)
	if f != nil || len(rows) != 2 || rows[0].RegionID != "1" || *rows[0].Share != 0 || *rows[0].AffinityIndex != 0 {
		t.Fatal(rows, f)
	}
	rows, f = parseDistribution([]byte(`{"results":[]}`), market)
	if f != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, f)
	}
}
