package mcpserver

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/service"
	"github.com/InstaRobot/search-stat/internal/trends"
	"github.com/InstaRobot/search-stat/internal/wordstat"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxResultBytes = 4 << 20
const maxEntries = 10000

// Reserve the larger protocol envelope, including the optional error flag.
// The SDK sets its private resultType field after the tool returns.
var resultEnvelopeBytes = func() int {
	b, err := json.Marshal(&mcp.CallToolResult{
		Meta:              mcp.Meta{mcp.MetaKeyServerInfo: serverInfo},
		Content:           []mcp.Content{&mcp.TextContent{}},
		StructuredContent: struct{}{},
		IsError:           true,
	})
	if err != nil {
		panic(err)
	}
	return len(b) - len(`{}`) + len(`,"resultType":"complete"`)
}()

type toolOutput interface {
	Metadata() service.Result
}

// JSON produced by encoding/json already escapes controls and HTML. Only
// quotes and backslashes need another byte in the text copy.
func copiesSize(data []byte) int {
	return 2*len(data) + bytes.Count(data, []byte{'"'}) + bytes.Count(data, []byte{'\\'})
}

func encodeResult(out toolOutput, limit int) (json.RawMessage, model.Status, error) {
	limit -= resultEnvelopeBytes
	meta := out.Metadata()
	if meta.Status == model.Error {
		return encodeHeader(meta, limit)
	}
	switch r := out.(type) {
	case service.MetricsResult:
		r.MetricsData = new(*r.MetricsData)
		return fitRows(&r.Result, r.Rows, limit, func(rows []service.MetricRow) any {
			r.Rows = rows
			return r
		})
	case service.IdeasResult:
		r.IdeasData = new(*r.IdeasData)
		direct := len(r.Items)
		return fitRows(&r.Result, append(slices.Clip(r.Items), r.Associations...), limit, func(rows []service.Idea) any {
			n := min(direct, len(rows))
			r.Items, r.Associations = rows[:n], rows[n:]
			return r
		})
	case service.TopicsResult:
		r.TopicsData = new(*r.TopicsData)
		rankings, trending, associations := r.Rankings, r.TrendRankings, r.AssociationRankings
		total := len(r.Candidates)
		return fitRows(&r.Result, r.Candidates, limit, func(rows []service.Topic) any {
			r.Candidates, r.Rankings, r.TrendRankings, r.AssociationRankings = rows, rankings, trending, associations
			if len(rows) < total {
				r.Rankings = retainedRankings(rankings, rows)
				if trending != nil {
					r.TrendRankings = retainedRankings(trending, rows)
				}
				if associations != nil {
					r.AssociationRankings = retainedRankings(associations, rows)
				}
				// Found, HistoryAttempted and the RSS counts describe work done.
				// Count complete and unverified candidates in the visible rows.
				r.Coverage.Admitted = len(rows)
				r.Coverage.HistoryComplete = 0
				for _, row := range rows {
					if row.History == model.Ready {
						r.Coverage.HistoryComplete++
					}
				}
				r.Coverage.Unverified = len(rows) - r.Coverage.HistoryComplete
			}
			return r
		})
	case listResult[trends.Item]:
		return fitList(r, limit)
	case listResult[wordstat.RegionRow]:
		return fitList(r, limit)
	default: // Capabilities have at most two entries with fixed fields.
		data, err := json.Marshal(out)
		return data, meta.Status, err
	}
}

func fitList[T any](r listResult[T], limit int) (json.RawMessage, model.Status, error) {
	return fitRows(&r.Result, r.Items, limit, func(rows []T) any {
		r.Items = rows
		return r
	})
}

func retainedRankings(lists map[string][]string, rows []service.Topic) map[string][]string {
	retained := make(map[string]bool, len(rows))
	for _, row := range rows {
		retained[row.ID] = true
	}
	result := make(map[string][]string, len(lists))
	for name, ids := range lists {
		result[name] = []string{}
		for _, id := range ids {
			if retained[id] {
				result[name] = append(result[name], id)
			}
		}
	}
	return result
}

var limited = model.Issue{Code: model.ResponseLimit, Source: model.Service, Message: "Tool response exceeds the output limit"}

func encodeHeader(meta service.Result, limit int) (json.RawMessage, model.Status, error) {
	data, err := json.Marshal(meta)
	if len(meta.Issues) > maxEntries || copiesSize(data) > limit {
		meta.Issues = meta.Usage.AppendWarning([]model.Issue{limited})
		data, err = json.Marshal(meta)
	}
	return data, meta.Status, err
}

// Bound the prefix before encoding the whole result: many input rows may
// share one long history. Never split a history or a candidate's evidence.
func fitRows[T any](meta *service.Result, rows []T, limit int, render func([]T) any) (json.RawMessage, model.Status, error) {
	n, size := 0, 0
prefix:
	for _, row := range rows {
		if n == maxEntries {
			break
		}
		switch r := any(row).(type) {
		case service.Idea:
			if len(r.Origins) > maxEntries {
				break prefix
			}
		case service.Topic:
			if len(r.Origins) > maxEntries {
				break prefix
			}
		}
		b, err := json.Marshal(row)
		if err != nil {
			return nil, "", err
		}
		size += copiesSize(b)
		if size > limit {
			break
		}
		n++
	}
	if n == len(rows) && len(meta.Issues) <= maxEntries {
		data, err := json.Marshal(render(rows))
		if err != nil || copiesSize(data) <= limit {
			return data, meta.Status, err
		}
	}
	meta.Status = model.Partial
	if len(meta.Issues) >= maxEntries {
		meta.Issues = meta.Usage.AppendWarning(meta.Issues[: maxEntries-2 : maxEntries-2])
	}
	meta.Issues = append(meta.Issues, limited)
	// Find the longest prefix including the warning and the surviving IDs.
	var best []byte
	for low, high := 1, n; low <= high; {
		mid := low + (high-low)/2
		data, err := json.Marshal(render(rows[:mid]))
		if err != nil {
			return nil, "", err
		}
		if copiesSize(data) <= limit {
			best, low = data, mid+1
		} else {
			high = mid - 1
		}
	}
	if best == nil {
		meta.Status = model.Error
		return encodeHeader(*meta, limit)
	}
	return best, meta.Status, nil
}
