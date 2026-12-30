package mcpserver

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/service"
	"github.com/InstaRobot/search-stat/internal/trends"
)

func TestTruncatedRankings(t *testing.T) {
	out := service.TopicsResult{
		Result: service.Result{Status: model.OK, Issues: []model.Issue{}, Usage: budget.Usage{PaidCalls: 2}},
		TopicsData: &service.TopicsData{
			Coverage:            service.Coverage{Found: 5, Admitted: 3, HistoryAttempted: 2, HistoryComplete: 2, Unverified: 1},
			Candidates:          []service.Topic{{ID: "a", History: model.Ready}, {ID: "b", History: model.Skipped}, {ID: "c", History: model.Ready, Phrase: strings.Repeat("я", 2000)}},
			Rankings:            map[string][]string{"popular": {"a"}},
			AssociationRankings: map[string][]string{"popular": {"c", "b"}, "growing": {"c"}},
		},
	}
	data, status, err := encodeResult(out, 4096)
	var got service.TopicsResult
	if err != nil || json.Unmarshal(data, &got) != nil || status != model.Partial || got.Status != status || got.TopicsData == nil || len(got.Candidates) != 2 ||
		!slices.Equal(got.Rankings["popular"], []string{"a"}) || !slices.Equal(got.AssociationRankings["popular"], []string{"b"}) ||
		got.AssociationRankings["growing"] == nil || len(got.AssociationRankings["growing"]) != 0 ||
		got.Coverage != (service.Coverage{Found: 5, Admitted: 2, HistoryAttempted: 2, HistoryComplete: 1, Unverified: 1}) || got.Issues[0].Code != model.ResponseLimit || got.Usage.PaidCalls != 2 {
		t.Fatalf("bad limited result: %s %v", data, err)
	}
}

func TestOversizedFirstRow(t *testing.T) {
	out := service.IdeasResult{
		Result:    service.Result{Status: model.OK, Issues: []model.Issue{}, Usage: budget.Usage{EstimatedKopecks: 2}},
		IdeasData: &service.IdeasData{Items: []service.Idea{{Origins: make([]model.Origin, 10001)}}},
	}
	data, status, err := encodeResult(out, 4<<20)
	var got service.IdeasResult
	if err != nil || json.Unmarshal(data, &got) != nil || status != model.Error || got.Status != status || got.IdeasData != nil || got.Issues[0].Code != model.ResponseLimit || got.Usage.EstimatedKopecks != 2 {
		t.Fatalf("bad error result: %.500s %v", data, err)
	}
}

func TestEscapedListResponseLimit(t *testing.T) {
	row := trends.Item{Title: strings.Repeat(`"\`, 300)}
	out := list(nil, budget.New(nil, 0), "RU", model.GoogleTrendsRSS, []trends.Item{row, row}, nil)
	for limit, want := range map[int]model.Status{2048: model.Error, 5000: model.Partial, 10000: model.OK} {
		data, status, err := encodeResult(out, limit)
		var got listResult[trends.Item]
		if err != nil || json.Unmarshal(data, &got) != nil || status != want || got.Status != want || status == model.Partial && len(got.Items) != 1 {
			t.Fatalf("limit=%d status=%s items=%d err=%v", limit, status, len(got.Items), err)
		}
	}
}
