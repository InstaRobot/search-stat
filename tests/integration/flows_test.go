package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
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
			server := testServer(t, vectorTransport(issueCode(c.Result)), issueCode(c.Result) == "not_configured")
			sdk := connect(t, server)
			if i == 0 {
				checkRegistry(t, sdk, server, registry.Tools)
			}
			a := sdkCall(t, sdk, c.Tool, c.Arguments)
			b := rawCall(t, server, c.Tool, c.Arguments)
			if !reflect.DeepEqual(a, b) {
				t.Fatalf("clients disagree: %v / %v", a, b)
			}
			compareVector(t, a, c.Result)
		})
	}
}

// IDs are local to one call. Compare their relationships and all stable fields,
// independently of the wording of human-readable issue messages.
func compareVector(t *testing.T, got, want object) {
	t.Helper()
	for _, result := range []object{got, want} {
		for _, issue := range result["issues"].([]any) {
			delete(issue.(object), "message")
		}
		rows, _ := result["candidates"].([]any)
		ids := map[any]int{}
		for i, row := range rows {
			c := row.(object)
			if _, exists := ids[c["id"]]; exists {
				t.Fatal("duplicate candidate ID")
			}
			ids[c["id"]] = i
			delete(c, "id")
		}
		for _, field := range []string{"rankings", "trend_rankings", "association_rankings"} {
			lists, _ := result[field].(object)
			for _, list := range lists {
				for i, id := range list.([]any) {
					pos, ok := ids[id]
					if !ok {
						t.Fatalf("unknown ranked ID %v", id)
					}
					list.([]any)[i] = pos
				}
			}
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("contract mismatch: got %+v, want %+v", got, want)
	}
}

func TestAC024_2_InvalidField(t *testing.T) {
	s := testServer(t, func(*http.Request) (*http.Response, error) {
		t.Error("unexpected provider call")
		return response("{}"), nil
	}, false)
	c := connect(t, s)
	checkInvalidField(t, c, s, "search_capabilities", object{"market": "RU", "unknown": true})
	var examples struct {
		Invalid []struct {
			Tool      string
			Arguments object
		}
	}
	readJSON(t, contracts+"examples.json", &examples)
	if len(examples.Invalid) != 7 {
		t.Fatal("incomplete negative vectors")
	}
	for _, tc := range examples.Invalid {
		t.Run(tc.Tool, func(t *testing.T) { checkInvalidField(t, c, s, tc.Tool, tc.Arguments) })
	}
}

func issueCode(result object) string {
	issues := result["issues"].([]any)
	if len(issues) == 0 {
		return ""
	}
	return issues[0].(object)["code"].(string)
}

func vectorTransport(code string) transport {
	return func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/trending/rss":
			if code == "provider_timeout" {
				return nil, context.DeadlineExceeded
			}
			market := r.URL.Query().Get("geo")
			item := `<item><title>мобильный интернет в турции</title><ht:approx_traffic>500+</ht:approx_traffic></item>`
			if market == "RS" {
				item = `<item><title>концерт</title><pubDate>Tue, 29 Dec 2026 17:00:00 +0100</pubDate><ht:approx_traffic>100+</ht:approx_traffic></item>`
			}
			return response(fmt.Sprintf(`<rss xmlns:ht="https://trends.google.com/trending/rss"><channel><link>https://trends.google.com/trending/rss?geo=%s</link>%s</channel></rss>`, market, item)), nil
		case "/v2/wordstat/getRegionsTree":
			return response(`{"regions":[{"id":"123","label":"Россия","children":[{"id":"213","label":"Москва"}]}]}`), nil
		case "/v2/wordstat/regions":
			return response(`{"results":[{"region":"213","count":"620","share":0.002,"affinityIndex":1.1}]}`), nil
		case "/v2/wordstat/topRequests":
			var q struct{ Phrase string }
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				return nil, err
			}
			phrase := strings.NewReplacer("!", "", "[", "", "]", "", "\"", "").Replace(q.Phrase)
			count := 7
			switch q.Phrase {
			case "интернет":
				return response(`{"totalCount":"50000","results":[{"phrase":"мобильный интернет","count":"12400"}],"associations":[]}`), nil
			case "интернет в турции":
				return response(`{"totalCount":"30000","results":[{"phrase":"мобильный интернет в турции","count":"12400"}],"associations":[{"phrase":"как установить esim для турции","count":"1800"}]}`), nil
			case "мобильный интернет в турции":
				return response(`{"totalCount":"12400","results":[],"associations":[]}`), nil
			case `"[!мобильный !интернет]"`:
				count = 810
			case `"[!мобильная !связь]"`:
				count = 540
			case `"[!туристическая !сим !карта]"`:
				count = 95
			}
			// Exact demand is in totalCount. The row repeats the broad demand.
			total := fmt.Sprintf(`"totalCount":"%d",`, count)
			if code == "missing_count" {
				total = ""
			}
			return response(fmt.Sprintf(`{%s"results":[{"phrase":%q,"count":"%d"}],"associations":[]}`, total, phrase, 40*count)), nil
		case "/v2/wordstat/dynamics":
			var q struct {
				Phrase           string
				FromDate, ToDate time.Time
			}
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				return nil, err
			}
			if q.Phrase == "мобильный интернет" {
				return response(`{"results":[{"date":"2026-11-01T00:00:00Z","count":"11000","share":0.002}]}`), nil
			}
			// Flat first year. The second year has distinct summer and autumn levels.
			base, summer, autumn := 12000, 15000, 12000
			if q.Phrase == "как установить esim для турции" {
				base, summer, autumn = 750, 1000, 1500
			}
			var rows []string
			for d := q.FromDate; !d.After(q.ToDate); d = d.AddDate(0, 1, 0) {
				count := base
				if d.Year() == 2026 && d.Month() >= time.September {
					count = autumn
				} else if d.Year() == 2026 && d.Month() >= time.June {
					count = summer
				}
				rows = append(rows, fmt.Sprintf(`{"date":%q,"count":"%d"}`, d.Format(time.RFC3339), count))
			}
			return response(`{"results":[` + strings.Join(rows, ",") + `]}`), nil
		default:
			return normal(r)
		}
	}
}

func TestEmergingZeroBaseOverMCP(t *testing.T) {
	s := testServer(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v2/wordstat/dynamics" {
			return normal(r)
		}
		var points []string
		for i := range 24 {
			date := time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC).AddDate(0, i, 0)
			count := 0
			if i >= 21 {
				count = 10
			}
			points = append(points, fmt.Sprintf(`{"date":%q,"count":"%d"}`, date.Format(time.RFC3339), count))
		}
		return response(`{"results":[` + strings.Join(points, ",") + `]}`), nil
	}, false)
	got := rawCall(t, s, "topic_candidates", object{"market": "RU", "seeds": []string{"новинка"}, "rankings": []string{"growing", "emerging"}, "ranking_priority": "emerging", "max_depth": 1})
	lists := got["rankings"].(object)
	row := got["candidates"].([]any)[0].(object)
	changes := row["changes"].(object)
	if len(lists["growing"].([]any)) != 0 || !reflect.DeepEqual(lists["emerging"], []any{row["id"]}) || changes["yoy_pct"] != nil || changes["delta_previous"] != 30.0 || row["peak_month"] != nil {
		t.Fatal(got)
	}
}

// The live API sends the date without a count for months it does not report.
func TestPossiblyNewOverMCP(t *testing.T) {
	s := testServer(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v2/wordstat/dynamics" {
			return normal(r)
		}
		var points []string
		for i := range 24 {
			date := time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC).AddDate(0, i, 0).Format(time.RFC3339)
			if i < 21 {
				points = append(points, fmt.Sprintf(`{"date":%q}`, date))
			} else {
				points = append(points, fmt.Sprintf(`{"date":%q,"count":"%d","share":1e-06}`, date, []int{46, 43, 101}[i-21]))
			}
		}
		return response(`{"results":[` + strings.Join(points, ",") + `]}`), nil
	}, false)
	got := rawCall(t, s, "topic_candidates", object{"market": "RU", "seeds": []string{"новинка"}})
	lists := got["rankings"].(object)
	row := got["candidates"].([]any)[0].(object)
	changes := row["changes"].(object)
	if !reflect.DeepEqual(lists["possibly_new"], []any{row["id"]}) || len(lists["emerging"].([]any)) != 0 || len(lists["growing"].([]any)) != 0 ||
		changes["recent"] != 190.0 || changes["year_ago"] != nil || changes["yoy_pct"] != nil || issueCode(got) != "missing_period" ||
		changes["previous_known"] != nil || changes["previous_known_months"] != 0.0 || !slices.Contains(row["reasons"].([]any), any("growth_unconfirmed")) {
		t.Fatal(got)
	}
	got = rawCall(t, s, "topic_candidates", object{"market": "RU", "seeds": []string{"новинка"}, "rankings": []string{"possibly_new"}, "ranking_priority": "possibly_new"})
	if lists := got["rankings"].(object); len(lists) != 1 || len(lists["possibly_new"].([]any)) != 1 {
		t.Fatal(got)
	}
}

func TestEmergingRankingAndVolumeOnly(t *testing.T) {
	s := testServer(t, vectorTransport(""), false)
	args := object{"market": "RU", "seeds": []string{"интернет в турции"}, "rankings": []string{"overall"}, "volume_weight": 1, "max_depth": 1, "include_associations": true}
	out := rawCall(t, s, "topic_candidates", args)
	if out["usage"].(object)["dynamics"] != 0.0 || len(out["rankings"].(object)["overall"].([]any)) != 1 || len(out["association_rankings"].(object)["overall"].([]any)) != 1 {
		t.Fatal(out)
	}
	args["rankings"] = []string{"emerging"}
	out = rawCall(t, s, "topic_candidates", args)
	if out["usage"].(object)["dynamics"] != 2.0 || len(out["rankings"].(object)["emerging"].([]any)) != 0 {
		t.Fatal(out)
	}
}

// A headline sharing one word with the seed used to take the whole budget.
func TestTrendTopicsAreSeparate(t *testing.T) {
	wordstat := vectorTransport("")
	s := testServer(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/trending/rss":
			return response(feed(`<item><title>турция</title></item>`)), nil
		case "/v2/wordstat/topRequests":
			var q struct{ Phrase string }
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				return nil, err
			}
			if q.Phrase == "турция" {
				return response(`{"totalCount":"900000","results":[{"phrase":"чемпионат турции","count":"900000"},{"phrase":"погода в турции","count":"800000"}]}`), nil
			}
			return response(`{"totalCount":"30000","results":[{"phrase":"интернет в турции","count":"30000"},{"phrase":"мобильный интернет в турции","count":"12400"}]}`), nil
		}
		return wordstat(r)
	}, false)
	args := object{
		"market": "RU", "seeds": []string{"интернет в турции"}, "include_google_trends": true,
		"trend_filter": object{"language": "ru"}, "budget_kopecks": 6,
	}
	out := rawCall(t, s, "topic_candidates", args)
	rows := out["candidates"].([]any)
	if len(rows) != 2 || out["usage"].(object)["dynamics"] != 2.0 || out["coverage"].(object)["rss_selected"] != 1.0 || !slices.Contains(out["stop_reasons"].([]any), any("budget_exhausted")) {
		t.Fatal("the headline should not take the author's budget", out)
	}
	args["budget_kopecks"] = 12
	out = rawCall(t, s, "topic_candidates", args)
	rows = out["candidates"].([]any)
	if out["status"] != "ok" || len(rows) != 4 || len(out["rankings"].(object)["popular"].([]any)) != 2 {
		t.Fatal(out)
	}
	trend := rows[2].(object)
	if trend["phrase"] != "чемпионат турции" || !slices.Contains(trend["reasons"].([]any), any("trend_only")) || slices.Contains(rows[0].(object)["reasons"].([]any), any("trend_only")) ||
		!reflect.DeepEqual(out["trend_rankings"].(object)["popular"], []any{trend["id"], rows[3].(object)["id"]}) {
		t.Fatal(out)
	}
	delete(args, "trend_filter")
	args["include_google_trends"] = false
	if out = rawCall(t, s, "topic_candidates", args); out["trend_rankings"] != nil {
		t.Fatal(out)
	}
}

func TestUnrelatedTrendKeepsHistoryBudget(t *testing.T) {
	wordstat := vectorTransport("")
	s := testServer(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/trending/rss" {
			return response(feed(`<item><title>погода в москве</title></item>`)), nil
		}
		return wordstat(r)
	}, false)
	for _, include := range []bool{false, true} {
		out := rawCall(t, s, "topic_candidates", object{
			"market": "RU", "seeds": []string{"интернет в турции"}, "include_google_trends": true,
			"include_associations": include, "max_depth": 1, "history_limit": 2, "result_limit": 2, "budget_kopecks": 6,
		})
		histories := 1.0
		if include {
			histories = 2
		}
		usage, coverage := out["usage"].(object), out["coverage"].(object)
		if out["status"] != "ok" || issueCode(out) != "literal_only" ||
			usage["rss"] != float64(1) || coverage["rss_selected"] != float64(0) ||
			usage["top"] != float64(1) || usage["dynamics"] != histories {
			t.Fatalf("unexpected trend selection or spending: %v, %v, %v", coverage, usage, out["issues"])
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

func TestPartialHistoryKeepsUnaffectedWindows(t *testing.T) {
	s := testServer(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v2/wordstat/dynamics" {
			points := make([]object, 24)
			for i := range points {
				points[i] = object{"date": time.Date(2024, time.Month(12+i), 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339), "count": "10"}
			}
			delete(points[9], "count")
			body, err := json.Marshal(object{"results": points})
			return response(string(body)), err
		}
		return normal(r)
	}, false)
	d := rawCall(t, s, "topic_candidates", object{"market": "RU", "seeds": []string{"чай"}})
	row := d["candidates"].([]any)[0].(object)
	changes := row["changes"].(object)
	if d["status"] != "partial" || issueCode(d) != "missing_period" || row["history"] != "incomplete" || changes["recent"] != 30.0 || changes["change_pct"] != 0.0 || changes["year_ago"] != nil || row["peak_month"] != nil || d["usage"].(object)["dynamics"] != 1.0 {
		t.Fatal(d)
	}
}
func TestMissingSeedCountIsVisible(t *testing.T) {
	s := testServer(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v2/wordstat/topRequests" {
			return response(`{"totalCount":"40","results":[{"phrase":"сосед","count":"7"}]}`), nil
		}
		return normal(r)
	}, false)
	d := rawCall(t, s, "topic_candidates", object{"market": "RU", "seeds": []string{"редкая фраза", "Редкая  фраза"}, "rankings": []string{"popular"}})
	seeds, _ := d["unranked_seeds"].([]any)
	if len(seeds) != 1 || seeds[0].(object)["phrase"] != "редкая фраза" || seeds[0].(object)["total_count"] != 40.0 || seeds[0].(object)["reason"] != "no_matching_row" || d["usage"].(object)["paid_calls"] != 1.0 || len(d["candidates"].([]any)) != 1 {
		t.Fatal(d)
	}
}

func TestHistoryResponseLimit(t *testing.T) {
	t.Run("large", func(t *testing.T) { checkHistoryLimit(t, 100, 469, "чай") })
	// Without the SDK's serverInfo this complete result fits, with it the result is 2 bytes over.
	t.Run("serverInfo", func(t *testing.T) { checkHistoryLimit(t, 92, 462, strings.Repeat("g", 17)) })
}

func checkHistoryLimit(t *testing.T, count, weeks int, phrase string) {
	t.Helper()
	first := time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC)
	points := make([]string, weeks)
	for i := range points {
		points[i] = fmt.Sprintf(`{"date":%q,"count":"7"}`, first.AddDate(0, 0, 7*i).Format(time.RFC3339))
	}
	s := testServer(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v2/wordstat/dynamics" {
			return response(`{"results":[` + strings.Join(points, ",") + `]}`), nil
		}
		return normal(r)
	}, false)
	phrases := make([]string, count)
	for i := range phrases {
		phrases[i] = phrase
	}
	const tool = "keyword_metrics"
	result := rawRPC(t, s, tool, object{"market": "RU", "window": "history", "phrases": phrases, "period": "week", "from": first.Format(time.DateOnly), "to": first.AddDate(0, 0, 7*weeks-1).Format(time.DateOnly)})
	data := checked(t, tool, result)
	rows := data["rows"].([]any)
	if len(rows) == 0 || len(rows) >= len(phrases) || data["status"] != "partial" || issueCode(data) != "response_limit" || data["usage"].(object)["dynamics"] != float64(1) {
		t.Fatalf("rows=%d status=%v issues=%v usage=%v", len(rows), data["status"], data["issues"], data["usage"])
	}
	for _, row := range rows {
		if len(row.(object)["points"].([]any)) != weeks {
			t.Fatal("truncated a history")
		}
	}
}
