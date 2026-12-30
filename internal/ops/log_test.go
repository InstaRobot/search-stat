package ops

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
)

func TestLogAllowlist(t *testing.T) {
	var buf bytes.Buffer
	h := Observe(&buf, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Record(r.Context(), r.Header.Get("Tool"), model.Status(r.Header.Get("Status")), budget.Usage{Top: 2, Currency: "secret"})
		Queue(r.Context(), time.Millisecond)
		if _, err := w.Write([]byte("secret")); err != nil {
			t.Error(err)
		}
	}))
	for _, tool := range []string{"keyword_ideas", "secret"} {
		r := httptest.NewRequest("POST", "/secret", nil)
		r.Header.Set("Tool", tool)
		r.Header.Set("Status", "secret")
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	if strings.Contains(buf.String(), "secret") || !strings.Contains(buf.String(), `"top":2`) || strings.Count(buf.String(), "keyword_ideas") != 1 || !strings.Contains(buf.String(), `"bytes":6`) {
		t.Fatal(buf.String())
	}
	Record(context.Background(), "secret", "", budget.Usage{})
}

type shortWriter struct{ *httptest.ResponseRecorder }

func (shortWriter) Write(p []byte) (int, error) { return len(p) - 1, http.ErrHandlerTimeout }
func TestIncompleteWrite(t *testing.T) {
	var buf bytes.Buffer
	h := Observe(&buf, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Record(r.Context(), "keyword_ideas", model.OK, budget.Usage{PaidCalls: 1, EstimatedKopecks: 2, Uncertain: true})
		_, _ = w.Write([]byte("secret"))
	}))
	h.ServeHTTP(shortWriter{httptest.NewRecorder()}, httptest.NewRequest("POST", "/mcp", nil))
	for _, field := range []string{`"status":"error"`, `"delivery_failed":true`, `"paid_calls":1`, `"estimated_kopecks":2`, `"uncertain":true`} {
		if !strings.Contains(buf.String(), field) {
			t.Fatal(buf.String())
		}
	}
}
func TestProcessStats(t *testing.T) {
	var stats totals
	for range 19 {
		stats.add(event{Duration: 10, Wait: 3, Status: model.OK})
	}
	stats.add(event{Duration: 500, Wait: 1, Status: model.Error})
	if stats.P95 != 10 || stats.QueueUS != 58 || stats.Statuses[model.OK] != 19 || stats.Statuses[model.Error] != 1 {
		t.Fatal("wrong process stats")
	}
}
