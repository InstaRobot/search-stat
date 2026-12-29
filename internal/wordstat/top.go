package wordstat

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

type TopRow struct {
	Phrase string
	Count  int64
}

// Top is shared read-only within one Call. TotalCount describes the expression,
// not any individual row.
type Top struct {
	Parent, Expression    string
	TotalCount            int64
	Results, Associations []TopRow
}

func (t *Top) AddIdeas(ideas *model.Candidates, scope model.Scope, depth int) {
	add := func(rows []TopRow, kind model.OriginKind) {
		for _, row := range rows {
			ideas.Add(scope, row.Phrase, depth, model.Origin{Parent: &t.Parent, Kind: kind, Count: &row.Count})
		}
	}
	add(t.Results, model.Results)
	add(t.Associations, model.Associations)
}

type topLookup func() (*Top, *provider.Failure)

func (c *Call) GetTop(phrase, match, device string, limit int) (*Top, *provider.Failure) {
	expr, issue := Expression(phrase, match, "rolling_30d")
	if issue != nil {
		return nil, &provider.Failure{Code: issue.Code}
	}
	if limit < 1 || limit > 2000 {
		return nil, &provider.Failure{Code: model.InvalidArgument}
	}
	if !validDevice(device) {
		return nil, &provider.Failure{Code: model.InvalidArgument}
	}
	// The verified market is fixed for the lifetime of c.
	scope := model.Scope{Device: device, Match: match, Period: "rolling_30d"}
	key := model.RequestKey{CandidateKey: scope.Key(phrase), Method: "topRequests", NumPhrases: limit}
	lookup := sync.OnceValues(func() (*Top, *provider.Failure) {
		data, fail := c.Request(budget.Top, map[string]any{
			"phrase": expr, "numPhrases": strconv.Itoa(limit), "devices": []string{"DEVICE_" + strings.ToUpper(device)},
		})
		if fail != nil {
			return nil, fail
		}
		return parseTop(data, phrase, expr)
	})
	shared, _ := c.tops.LoadOrStore(key, topLookup(lookup))
	return shared.(topLookup)()
}

func parseCount(raw string) (int64, bool) {
	n, err := strconv.ParseUint(raw, 10, 53)
	return int64(n), err == nil
}

type wireRow struct{ Phrase, Count string }

func validText(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= 400
}

func parseRows(rows []wireRow) ([]TopRow, bool) {
	if rows == nil {
		return nil, false
	}
	out := make([]TopRow, len(rows))
	for i, row := range rows {
		count, ok := parseCount(row.Count)
		if !ok || !validText(row.Phrase) {
			return nil, false
		}
		out[i] = TopRow{Phrase: row.Phrase, Count: count}
	}
	return out, true
}

func parseTop(data []byte, parent, expr string) (*Top, *provider.Failure) {
	var raw struct {
		TotalCount            string
		Results, Associations []wireRow
	}
	invalid := &provider.Failure{Code: model.InvalidProviderData}
	if json.Unmarshal(data, &raw) != nil {
		return nil, invalid
	}
	total, ok := parseCount(raw.TotalCount)
	results, validResults := parseRows(raw.Results)
	associations, validAssociations := parseRows(raw.Associations)
	if !ok || !validResults || !validAssociations {
		return nil, invalid
	}
	return &Top{Parent: parent, Expression: expr, TotalCount: total, Results: results, Associations: associations}, nil
}

func validDevice(device string) bool {
	return device == "all" || device == "phone" || device == "desktop" || device == "tablet"
}
