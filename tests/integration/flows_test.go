package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

const contracts = "../../docs/discovery/2026-12-29-search-stat/contracts/"

type object = map[string]any

func TestAC024_1_Clients(t *testing.T) {
	var registry struct{ Tools []object }
	readJSON(t, contracts+"tools.json", &registry)
	var examples struct {
		Cases []struct {
			Tool              string
			Arguments, Result object
		}
	}
	readJSON(t, contracts+"examples.json", &examples)
	if len(examples.Cases) != 19 || len(registry.Tools) != 6 {
		t.Fatal("incomplete contract")
	}
	for i, c := range examples.Cases {
		t.Run(fmt.Sprintf("%02d_%s", i, c.Tool), func(t *testing.T) {
			server := testServer(t, vectorTransport(c.Result), issueCode(c.Result) == "not_configured")
			sdk := connect(t, server)
			if i == 0 {
				checkRegistry(t, sdk, server, registry.Tools)
			}
			a := sdkCall(t, sdk, c.Tool, c.Arguments)
			b := rawCall(t, server, c.Tool, c.Arguments)
			if !reflect.DeepEqual(a, b) {
				t.Fatalf("clients disagree: %v / %v", a, b)
			}
			if c.Arguments["match"] == "exact" && c.Arguments["window"] == "rolling_30d" {
				for _, field := range []string{"rows", "usage"} {
					if !reflect.DeepEqual(a[field], c.Result[field]) {
						t.Errorf("%s = %v, want %v", field, a[field], c.Result[field])
					}
				}
			}
			if a["status"] != c.Result["status"] || issueCode(a) != issueCode(c.Result) || a["market"] != c.Arguments["market"] {
				t.Fatalf("want %v %s, got %v %v", c.Result["status"], issueCode(c.Result), a["status"], a["issues"])
			}
		})
	}
}

func TestAC024_2_InvalidField(t *testing.T) {
	s := testServer(t, func(*http.Request) (*http.Response, error) {
		t.Error("unexpected provider call")
		return response("{}"), nil
	}, false)
	checkInvalidField(t, connect(t, s), s)
}

func issueCode(result object) string {
	issues := result["issues"].([]any)
	if len(issues) == 0 {
		return ""
	}
	return issues[0].(object)["code"].(string)
}

func vectorTransport(result object) transport {
	code := issueCode(result)
	return func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/trending/rss":
			if code == "provider_timeout" {
				return nil, context.DeadlineExceeded
			}
			return response(strings.ReplaceAll(feed("<item><title>мобильный интернет</title></item>"), "geo=RU", "geo="+r.URL.Query().Get("geo"))), nil
		case "/v2/wordstat/regions":
			return response(`{"results":[]}`), nil
		case "/v2/wordstat/topRequests":
			var q struct{ Phrase string }
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				return nil, err
			}
			phrase := strings.NewReplacer("!", "", "[", "", "]", "", "\"", "").Replace(q.Phrase)
			count := 7
			switch q.Phrase {
			case `"[!мобильный !интернет]"`:
				count = 810
			case `"[!мобильная !связь]"`:
				count = 540
			case `"[!туристическая !сим !карта]"`:
				count = 95
			}
			if code == "no_exact_match" {
				phrase += " другой"
			}
			return response(fmt.Sprintf(`{"totalCount":"1000","results":[{"phrase":%q,"count":"%d"}],"associations":[]}`, phrase, count)), nil
		case "/v2/wordstat/dynamics":
			var q struct{ FromDate, ToDate time.Time }
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				return nil, err
			}
			var rows []string
			for d := q.FromDate; !d.After(q.ToDate); d = d.AddDate(0, 1, 0) {
				if code == "missing_period" && d == q.FromDate {
					continue
				}
				rows = append(rows, fmt.Sprintf(`{"date":%q,"count":"7"}`, d.Format(time.RFC3339)))
			}
			return response(`{"results":[` + strings.Join(rows, ",") + `]}`), nil
		default:
			return normal(r)
		}
	}
}

func TestSameMetric(t *testing.T) {
	s := testServer(t, normal, false)
	c := connect(t, s)
	topic := sdkCall(t, c, "topic_candidates", object{"market": "RU", "seeds": []string{"tea"}, "rankings": []string{"popular"}, "max_depth": 1})
	metric := rawCall(t, s, "keyword_metrics", object{"market": "RU", "phrases": []string{"tea"}, "match": "broad", "window": "rolling_30d"})
	for key, result := range map[string]object{"candidates": topic, "rows": metric} {
		rows := result[key].([]any)
		if len(rows) != 1 || rows[0].(object)["phrase"] != "tea" || rows[0].(object)["count_30d"] != float64(7) {
			t.Fatalf("%s: %v", key, rows)
		}
	}
}
