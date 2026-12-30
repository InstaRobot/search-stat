package wordstat

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"testing"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

type recorder struct {
	tree    []byte
	fail    *provider.Failure
	methods []budget.Method
	bodies  []string
}

func (r *recorder) Wordstat(_ context.Context, _ *budget.Ledger, m budget.Method, p []byte) ([]byte, *provider.Failure) {
	r.methods = append(r.methods, m)
	r.bodies = append(r.bodies, string(p))
	if m == budget.Tree {
		return r.tree, r.fail
	}
	if m == budget.Distribution {
		return []byte(`{"results":[]}`), nil
	}
	return []byte("ok"), nil
}
func fixture(t *testing.T) (*recorder, config.Wordstat) {
	t.Helper()
	data, err := os.ReadFile("testdata/tree.json")
	if err != nil {
		t.Fatal(err)
	}
	return &recorder{tree: data}, config.Wordstat{FolderID: "demo", Markets: map[string]config.Region{
		"RU": {ID: "123", Label: "Россия"}, "RS": {ID: "456", Label: "Сербия"},
	}}
}

func TestDefaultFolderOmittedFromEveryRequest(t *testing.T) {
	r, cfg := fixture(t)
	cfg.FolderID = ""
	call := NewCall(t.Context(), r, budget.New(nil, 3), cfg, "RS")
	for _, method := range []budget.Method{budget.Top, budget.Dynamics} {
		if _, fail := call.Request(method, map[string]any{"phrase": "test", "folderId": "override", "FOLDERID": "override"}); fail != nil {
			t.Fatal(fail)
		}
	}
	if _, fail := call.GetRegionsDistribution("test", "broad", "phone", "cities", 1); fail != nil {
		t.Fatal(fail)
	}
	if len(r.bodies) != 4 || r.methods[0] != budget.Tree {
		t.Fatal(r.methods)
	}
	for i, body := range r.bodies {
		var req map[string]any
		if err := json.Unmarshal([]byte(body), &req); err != nil || req == nil {
			t.Fatalf("invalid request: %s", body)
		}
		if _, ok := req["folderId"]; ok || req["FOLDERID"] != nil {
			t.Errorf("unexpected folder override: %s", body)
		}
		switch r.methods[i] {
		case budget.Tree:
			if len(req) != 0 {
				t.Errorf("expected an empty JSON object: %s", body)
			}
		case budget.Top, budget.Dynamics:
			if regions, ok := req["regions"].([]any); !ok || len(regions) != 1 || regions[0] != "456" {
				t.Errorf("country filter missing: %s", body)
			}
		case budget.Distribution:
			if req["region"] != "REGION_CITIES" {
				t.Errorf("level missing: %s", body)
			}
		}
	}
}

func TestMarketScope(t *testing.T) {
	r, cfg := fixture(t)
	for _, country := range []string{"RU", "RS"} {
		start := len(r.methods)
		call := NewCall(t.Context(), r, budget.New(nil, 2), cfg, country)
		market, fail := call.Resolve()
		if fail != nil {
			t.Fatal(fail)
		}
		want := map[string]string{"124": "Область", "125": "Город"}
		if country == "RS" {
			want = map[string]string{"457": "Белград"}
		}
		if !maps.Equal(market.labels, want) {
			t.Fatal(market.labels)
		}
		for _, method := range []budget.Method{budget.Top, budget.Dynamics} {
			body, fail := call.Request(method, map[string]any{"phrase": "test", "regions": []string{"1"}})
			if fail != nil || string(body) != "ok" {
				t.Fatal(fail)
			}
			var req struct {
				FolderID, Phrase string
				Regions          []string
			}
			if err := json.Unmarshal([]byte(r.bodies[len(r.bodies)-1]), &req); err != nil || req.FolderID != "demo" || req.Phrase != "test" || len(req.Regions) != 1 || req.Regions[0] != cfg.Markets[country].ID {
				t.Fatal(r.bodies)
			}
		}
		if len(r.methods) != start+3 || r.methods[start] != budget.Tree || r.bodies[start] != `{"folderId":"demo"}` || r.methods[start+1] != budget.Top || r.methods[start+2] != budget.Dynamics {
			t.Fatal(r.methods, r.bodies)
		}
	}
}

func TestNoGlobalFallback(t *testing.T) {
	for _, tc := range []struct {
		name, tree string
		code       model.Code
	}{
		{"missing", `{"regions":[{"id":"123","label":"Россия"}]}`, model.UnsupportedMarket},
		{"wrong label", `{"regions":[{"id":"456","label":"Россия"}]}`, model.UnsupportedMarket},
		{"empty", `{"regions":[]}`, model.UnsupportedMarket},
		{"broken", `{`, model.InvalidProviderData},
		{"no regions", `{}`, model.InvalidProviderData},
		{"bad child", `{"regions":[{"id":"456","label":"Сербия","children":[{}]}]}`, model.InvalidProviderData},
		{"duplicate", `{"regions":[{"id":"456","label":"Сербия"},{"id":"456","label":"Россия"}]}`, model.InvalidProviderData},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, cfg := fixture(t)
			r.tree = []byte(tc.tree)
			call := NewCall(t.Context(), r, budget.New(nil, 1), cfg, "RS")
			for range 2 {
				if _, fail := call.Request(budget.Top, nil); fail == nil || fail.Code != tc.code {
					t.Fatal(fail)
				}
			}
			if len(r.methods) != 1 || r.methods[0] != budget.Tree {
				t.Fatal(r.methods)
			}
		})
	}
}

func TestMarketAccess(t *testing.T) {
	r, cfg := fixture(t)
	r.fail = &provider.Failure{Code: model.ProviderDenied, Status: 403}
	if _, fail := NewCall(t.Context(), r, budget.New(nil, 0), cfg, "XX").Resolve(); fail == nil || fail.Code != model.UnsupportedMarket || len(r.methods) != 0 {
		t.Fatal(fail)
	}
	if _, fail := NewCall(t.Context(), r, budget.New(nil, 0), cfg, "RS").Resolve(); fail != r.fail {
		t.Fatal(fail)
	}
}

func TestTreeExpiresBetweenCalls(t *testing.T) {
	r, cfg := fixture(t)
	resolve := func() (*Market, *provider.Failure) {
		return NewCall(t.Context(), r, budget.New(nil, 0), cfg, "RS").Resolve()
	}
	m, fail := resolve()
	if fail != nil {
		t.Fatal(fail)
	}
	if label, ok := m.Descendant("457"); !ok || label != "Белград" {
		t.Fatal(label)
	}
	if _, ok := m.Descendant("125"); ok {
		t.Fatal("foreign city")
	}
	r.tree = []byte(`{"regions":[]}`)
	if _, fail := resolve(); fail == nil || fail.Code != model.UnsupportedMarket {
		t.Fatal(fail)
	}
}
