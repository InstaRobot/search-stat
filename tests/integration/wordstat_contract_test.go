package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"testing"
)

func TestWordstatRequestContract(t *testing.T) {
	for _, tc := range []struct {
		tool       string
		args       object
		path, body string
	}{
		{"keyword_metrics", object{"phrases": []string{"red tea"}, "window": "rolling_30d", "match": "exact"}, "topRequests", `{"phrase":"\"[!red !tea]\"","devices":["DEVICE_TABLET"],"regions":["123"],"numPhrases":"50"}`},
		{"keyword_ideas", object{"seeds": []string{"tea"}, "limit": 9}, "topRequests", `{"phrase":"tea","devices":["DEVICE_TABLET"],"regions":["123"],"numPhrases":"9"}`},
		{"keyword_regions", object{"phrase": "tea", "level": "regions"}, "regions", `{"phrase":"tea","devices":["DEVICE_TABLET"],"region":"REGION_REGIONS"}`},
		{"keyword_regions", object{"phrase": "tea", "level": "all"}, "regions", `{"phrase":"tea","devices":["DEVICE_TABLET"],"region":"REGION_ALL"}`},
		{"keyword_metrics", object{"phrases": []string{"tea"}, "window": "history", "from": "2026-11-02", "to": "2026-11-08", "period": "day"}, "dynamics", `{"phrase":"tea","devices":["DEVICE_TABLET"],"regions":["123"],"period":"PERIOD_DAILY","fromDate":"2026-11-02T00:00:00Z","toDate":"2026-11-08T00:00:00Z"}`},
		{"keyword_metrics", object{"phrases": []string{"tea"}, "window": "history", "from": "2026-11-02", "to": "2026-11-08", "period": "week"}, "dynamics", `{"phrase":"tea","devices":["DEVICE_TABLET"],"regions":["123"],"period":"PERIOD_WEEKLY","fromDate":"2026-11-02T00:00:00Z","toDate":"2026-11-08T00:00:00Z"}`},
		{"topic_candidates", object{"seeds": []string{"tea"}, "max_depth": 1}, "topRequests", `{"phrase":"tea","devices":["DEVICE_TABLET"],"regions":["123"],"numPhrases":"50"}`},
	} {
		t.Run(tc.tool+"/"+tc.path, func(t *testing.T) {
			tc.args["market"] = "RU"
			calls := []string{"getRegionsTree", tc.path}
			bodies := []string{"{}", tc.body}
			if tc.tool == "topic_candidates" {
				tc.args["source_options"] = object{"yandex_wordstat": object{"device": "tablet"}}
				calls = append(calls, "dynamics")
				bodies = append(bodies, `{"phrase":"tea","devices":["DEVICE_TABLET"],"regions":["123"],"period":"PERIOD_MONTHLY","fromDate":"2024-12-01T00:00:00Z","toDate":"2026-11-30T00:00:00Z"}`)
			} else {
				tc.args["device"] = "tablet"
			}
			srv := testServer(t, func(r *http.Request) (*http.Response, error) {
				if len(calls) == 0 {
					t.Error("unexpected call")
					return response("{}"), nil
				}
				method := calls[0]
				var got, want object
				if r.Method != "POST" || r.URL.Path != "/v2/wordstat/"+method || json.NewDecoder(r.Body).Decode(&got) != nil || json.Unmarshal([]byte(bodies[0]), &want) != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("got %s %v want %s %v", r.URL.Path, got, method, want)
				}
				calls, bodies = calls[1:], bodies[1:]
				switch method {
				case "getRegionsTree":
					return normal(r)
				case "topRequests":
					return response(`{"totalCount":"6","results":[{"phrase":"tea","count":"5"}],"associations":[]}`), nil
				default:
					return response(`{"results":[]}`), nil
				}
			}, false)
			rawCall(t, srv, tc.tool, tc.args)
			if len(calls) > 0 {
				t.Fatal("missing", calls)
			}
		})
	}
}

func TestSparseWordstat(t *testing.T) {
	for _, tc := range []struct {
		name, body, match, issue string
		count                    any
	}{
		{"only total", `{"totalCount":"45"}`, "broad", "", 45.0},
		{"empty object", `{}`, "broad", "missing_count", nil},
		{"total zero", `{"totalCount":"0"}`, "phrase", "", 0.0},
		// With operators the live API counts them in totalCount only. The
		// matching row still carries the broad demand for the same words.
		{"exact below broad row", `{"totalCount":"32215","results":[{"phrase":"red tea","count":"6242808"}],"associations":[]}`, "exact", "", 32215.0},
		{"exact without rows", `{"totalCount":"489"}`, "exact", "", 489.0},
		{"exact reordered row", `{"totalCount":"45","results":[{"phrase":"tea red","count":"900"}]}`, "exact", "", 45.0},
		{"exact row without count", `{"totalCount":"45","results":[{"phrase":"red tea"}]}`, "exact", "", 45.0},
		{"exact broad row only", `{"results":[{"phrase":"red tea","count":"28"}],"associations":[{"phrase":"tea","count":"99"}]}`, "exact", "missing_count", nil},
		{"exact empty object", `{}`, "exact", "missing_count", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := testServer(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/v2/wordstat/getRegionsTree" {
					return normal(r)
				}
				return response(tc.body), nil
			}, false)
			got := rawCall(t, srv, "keyword_metrics", object{"market": "RU", "phrases": []string{"red tea"}, "window": "rolling_30d", "match": tc.match})
			if issueCode(got) != tc.issue || got["rows"] == nil || got["rows"].([]any)[0].(object)["count_30d"] != tc.count || got["usage"].(object)["paid_calls"] != 1.0 {
				t.Fatal(got)
			}
		})
	}
}

func TestSparseHistoryAndRegions(t *testing.T) {
	srv := testServer(t, func(r *http.Request) (*http.Response, error) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch r.URL.Path {
		case "/v2/wordstat/getRegionsTree":
			return response(`{"regions":[{"id":"123","label":"Россия","children":[{"id":"7","label":"A"},{"id":"8","label":"B"}]}]}`), nil
		case "/v2/wordstat/dynamics":
			return response(`{"results":[{"date":"2026-09-01T00:00:00Z","count":"0"},{"date":"2026-10-01T00:00:00Z"},{"date":"2026-11-01T00:00:00Z","count":"12","share":1.5}]}`), nil
		default:
			return response(`{"results":[{"region":"7"},{"region":"8","count":"12","share":1.5}]}`), nil
		}
	}, false)
	h := rawCall(t, srv, "keyword_metrics", object{"market": "RU", "window": "history", "phrases": []string{"tea"}, "from": "2026-09-01", "to": "2026-11-30", "period": "month"})
	if h["status"] != "partial" || issueCode(h) != "missing_period" {
		t.Error(h)
	} else {
		pts := h["rows"].([]any)[0].(object)["points"].([]any)
		if pts[0].(object)["count"] != 0.0 || pts[1].(object)["count"] != nil || pts[2].(object)["count"] != 12.0 || pts[2].(object)["share"] != 1.5 {
			t.Error(h)
		}
	}
	r := rawCall(t, srv, "keyword_regions", object{"market": "RU", "phrase": "tea", "level": "regions"})
	if r["status"] != "partial" || issueCode(r) != "missing_count" || r["items"].([]any)[0].(object)["count_30d"] != 12.0 || r["items"].([]any)[1].(object)["count_30d"] != nil {
		t.Error(r)
	}
}
