package wordstat

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

var historyNow = time.Date(2026, 12, 30, 0, 30, 0, 0, time.FixedZone("CET", 3600))

func TestHistoryBounds(t *testing.T) {
	for _, tc := range []struct {
		period, from, to string
		valid            bool
	}{
		{"day", "2026-12-28", "2026-12-28", true},
		{"day", "2026-12-29", "2026-12-29", false},
		{"day", "2026-02-29", "2026-03-01", false},
		{"day", "2026-01-02", "2026-01-01", false},
		{"day", "1900-01-01", "2026-01-01", false},
		{"week", "2026-12-21", "2026-12-27", true},
		{"week", "2026-12-22", "2026-12-27", false},
		{"week", "2026-12-21", "2026-12-26", false},
		{"month", "2024-02-01", "2024-02-29", true},
		{"month", "2024-02-01", "2024-02-28", false},
		{"month", "2024-02-02", "2024-02-29", false},
		{"month", "2026-12-01", "2026-12-31", false},
		{"year", "2025-01-01", "2025-12-31", false},
	} {
		_, issue := NewHistoryRange(tc.period, tc.from, tc.to, historyNow)
		if (issue == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, issue)
		}
	}
}

func TestMonthlyHistory(t *testing.T) {
	data, err := os.ReadFile("testdata/history.json")
	if err != nil {
		t.Fatal(err)
	}
	call, _ := topFixture(t)
	if _, fail := call.Resolve(); fail != nil {
		t.Fatal(fail)
	}
	requests := 0
	call.send = func(m budget.Method, p []byte) ([]byte, *provider.Failure) {
		requests++
		var q struct {
			Phrase, Period, FromDate, ToDate string
			Devices, Regions                 []string
		}
		if m != budget.Dynamics || json.Unmarshal(p, &q) != nil || q.Phrase != "чай" || q.Period != "PERIOD_MONTHLY" || q.FromDate != "2026-09-01T00:00:00Z" || q.ToDate != "2026-11-30T00:00:00Z" || q.Devices[0] != "DEVICE_PHONE" || q.Regions[0] != "123" {
			t.Fatal(string(p))
		}
		return data, nil
	}
	span, _ := NewHistoryRange("month", "2026-09-01", "2026-11-30", historyNow)
	for _, phrase := range []string{"чай", "ЧАЙ"} {
		h, f := call.GetDynamics(phrase, "broad", "phone", span)
		if f != nil || h.Reason != model.MissingPeriod || len(h.Points) != 3 {
			t.Fatal(h, f)
		}
		a, b, c := h.Points[0], h.Points[1], h.Points[2]
		if *a.Count != 0 || *a.Share != 0.002 || b.Date != "2026-10-01" || b.Count != nil || b.Share != nil || *c.Count != 5 || *c.Share != 0.002 {
			t.Fatal(h)
		}
	}
	if requests != 1 {
		t.Fatal(requests)
	}
}

func TestHistoryConflict(t *testing.T) {
	span, _ := NewHistoryRange("week", "2026-12-14", "2026-12-27", historyNow)
	h, f := parseDynamics([]byte(`{"results":[{"date":"2026-12-14T00:00:00Z","count":"1"},{"date":"2026-12-14T00:00:00Z","count":"2"},{"date":"2026-12-21T00:00:00Z","count":"3"}]}`), span)
	if f != nil || h.Reason != model.InvalidProviderData || h.Points[0].Count != nil || *h.Points[1].Count != 3 || h.Points[1].Share != nil {
		t.Fatal(h, f)
	}
}

func TestBadHistory(t *testing.T) {
	span, _ := NewHistoryRange("day", "2026-12-14", "2026-12-14", historyNow)
	for _, raw := range []string{`{"error":"failed"}`, `{"results":null}`, `{"results":[{"date":"2026-12-15T00:00:00Z","count":"1"}]}`, `{"results":[{"date":"2026-12-14T00:00:00Z","count":"-1"}]}`, `{"results":[{"date":"2026-12-14T00:00:00Z","count":"1","share":"NaN"}]}`, `{"results":[{"date":"2026-12-14T00:00:00Z","count":"1","share":101}]}`} {
		if _, f := parseDynamics([]byte(raw), span); f == nil || f.Code != model.InvalidProviderData {
			t.Error(raw)
		}
	}
}
