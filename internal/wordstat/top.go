package wordstat

import (
	"bytes"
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

// Top is shared read-only within one Call. TotalCount is the demand for the
// expression with its operators. Row counts are always broad.
type Top struct {
	Parent, Expression                  string
	TotalCount                          *int64
	MissingResults, MissingAssociations bool
	MissingParentCount                  bool
	Results, Associations               []TopRow
}

func (t *Top) AddIdeas(ideas *model.Candidates, scope model.Scope, depth int) {
	t.AddResults(ideas, scope, depth)
	t.AddAssociations(ideas, scope, depth)
}

func (t *Top) AddResults(ideas *model.Candidates, scope model.Scope, depth int) {
	for _, row := range t.Results {
		ideas.Add(scope, row.Phrase, depth, model.Origin{Parent: &t.Parent, Kind: model.Results, Count: &row.Count})
	}
}

func (t *Top) AddAssociations(ideas *model.Candidates, scope model.Scope, depth int) {
	for _, row := range t.Associations {
		ideas.Add(scope, row.Phrase, depth, model.Origin{Parent: &t.Parent, Kind: model.Associations, Count: &row.Count})
	}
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
	lookup := sync.OnceValues(func() (result *Top, fail *provider.Failure) {
		defer func() { c.observe(fail) }()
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

// ProtoJSON may omit default values. Absence is not a measured zero.
type wireCount struct{ value *int64 }

func (c *wireCount) UnmarshalJSON(b []byte) error {
	var raw string
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	n, err := strconv.ParseUint(raw, 10, 53)
	if err == nil {
		c.value = new(int64(n))
	}
	return err
}

// Permit an empty response object, but reject null and unrelated documents.
func decodeResponse(data []byte, dst any, fields ...string) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) != nil || obj == nil {
		return false
	}
	recognized := len(obj) == 0
	for _, k := range fields {
		if v, ok := obj[k]; ok {
			if bytes.Equal(v, []byte("null")) {
				return false
			}
			recognized = true
		}
	}
	return recognized && json.Unmarshal(data, dst) == nil
}

type wireRow struct {
	Phrase string
	Count  wireCount
}

func validText(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= 400
}

func parseRows(rows []wireRow) ([]TopRow, bool) {
	out := make([]TopRow, 0, len(rows))
	for _, row := range rows {
		if !validText(row.Phrase) {
			return nil, false
		}
		if row.Count.value != nil {
			out = append(out, TopRow{Phrase: row.Phrase, Count: *row.Count.value})
		}
	}
	return out, true
}

func parseTop(data []byte, parent, expr string) (*Top, *provider.Failure) {
	var raw struct {
		TotalCount            wireCount
		Results, Associations []wireRow
	}
	invalid := &provider.Failure{Code: model.InvalidProviderData}
	if !decodeResponse(data, &raw, "totalCount", "results", "associations") {
		return nil, invalid
	}
	results, validResults := parseRows(raw.Results)
	associations, validAssociations := parseRows(raw.Associations)
	if !validResults || !validAssociations {
		return nil, invalid
	}
	top := &Top{
		Parent: parent, Expression: expr, TotalCount: raw.TotalCount.value,
		MissingResults:      len(results) != len(raw.Results),
		MissingAssociations: len(associations) != len(raw.Associations),
		Results:             results, Associations: associations,
	}
	if len(results) != len(raw.Results) {
		scope := model.Scope{}
		key := scope.Key(parent)
		for _, row := range raw.Results {
			if row.Count.value == nil && scope.Key(row.Phrase) == key {
				top.MissingParentCount = true
				break
			}
		}
	}
	return top, nil
}

func validDevice(device string) bool {
	return device == "all" || device == "phone" || device == "desktop" || device == "tablet"
}
