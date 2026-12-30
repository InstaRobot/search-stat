package integration

import (
	"net/http"
	"reflect"
	"slices"
	"testing"
)

func TestTopicAssociationRankings(t *testing.T) {
	srv := testServer(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v2/wordstat/topRequests" {
			return response(`{"results":[{"phrase":"чай","count":"40"}],"associations":[{"phrase":"кофе","count":"500000"},{"phrase":"ЧАЙ","count":"40"}]}`), nil
		}
		return vectorTransport("")(r)
	}, false)
	args := object{"market": "RU", "seeds": []string{"чай"}, "result_limit": 1}
	base := rawCall(t, srv, "topic_candidates", args)
	if base["status"] != "ok" || base["association_rankings"] != nil || base["usage"].(object)["dynamics"] != 1.0 || base["coverage"].(object)["found"] != 1.0 || len(base["candidates"].([]any)) != 1 {
		t.Fatal("default should spend only on direct queries", base)
	}
	direct := base["candidates"].([]any)[0].(object)
	if direct["phrase"] != "чай" || direct["score"] == nil {
		t.Fatal(direct)
	}
	args["include_associations"] = true
	full := rawCall(t, srv, "topic_candidates", args)
	rows := full["candidates"].([]any)
	if len(rows) != 2 || full["usage"].(object)["dynamics"] != 2.0 || !reflect.DeepEqual(full["rankings"], base["rankings"]) || rows[0].(object)["score"] != direct["score"] {
		t.Fatal("association changed the primary list or scores", full)
	}
	related := rows[1].(object)
	if related["phrase"] != "кофе" || !slices.Contains(related["reasons"].([]any), any("association_only")) || !reflect.DeepEqual(full["association_rankings"].(object)["overall"], []any{related["id"]}) {
		t.Fatal(full)
	}
	args["budget_kopecks"] = 4
	limited := rawCall(t, srv, "topic_candidates", args)
	if limited["usage"].(object)["paid_calls"] != 2.0 || !reflect.DeepEqual(limited["rankings"], base["rankings"]) || len(limited["association_rankings"].(object)["overall"].([]any)) != 0 || limited["candidates"].([]any)[1].(object)["history"] != "skipped" {
		t.Fatal("the direct history should have priority", limited)
	}
	args["rankings"] = []string{"popular"}
	popular := rawCall(t, srv, "topic_candidates", args)
	if popular["usage"].(object)["paid_calls"] != 1.0 || !reflect.DeepEqual(popular["association_rankings"], object{"popular": []any{related["id"]}}) {
		t.Fatal(popular)
	}
}

func TestOnlyAssociations(t *testing.T) {
	srv := testServer(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v2/wordstat/topRequests" {
			return response(`{"associations":[{"phrase":"кофе","count":"24"},{"phrase":"молоко"}]}`), nil
		}
		return normal(r)
	}, false)
	args := object{"market": "RU", "seeds": []string{"чай"}, "rankings": []string{"popular"}, "max_depth": 2}
	base := rawCall(t, srv, "topic_candidates", args)
	if base["status"] != "ok" || len(base["candidates"].([]any)) != 0 || len(base["unranked_seeds"].([]any)) != 1 {
		t.Fatal(base)
	}
	args["include_associations"] = true
	out := rawCall(t, srv, "topic_candidates", args)
	if issueCode(out) != "missing_count" || len(out["rankings"].(object)["popular"].([]any)) != 0 || len(out["association_rankings"].(object)["popular"].([]any)) != 1 || out["usage"].(object)["top"] != 1.0 {
		t.Fatal(out)
	}
}
