package integration

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestProviderPanicRetainsUsage(t *testing.T) {
	s := testServer(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v2/wordstat/topRequests" {
			panic("private upstream data")
		}
		return normal(r)
	}, false)
	data := rawCall(t, s, "keyword_metrics", object{"market": "RU", "phrases": []string{"tea"}, "window": "rolling_30d"})
	usage := data["usage"].(object)
	if data["market"] != "RU" || data["status"] != "error" || issueCode(data) != "internal_error" || usage["paid_calls"] != float64(1) || usage["uncertain"] != true || strings.Contains(fmt.Sprint(data), "private upstream data") {
		t.Fatal(data)
	}
	if d := rawCall(t, s, "search_capabilities", object{"market": "RU", "sources": []string{"yandex_wordstat"}}); d["status"] != "ok" {
		t.Fatal(d)
	}
}
