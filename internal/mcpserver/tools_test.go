package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
	"github.com/InstaRobot/search-stat/internal/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fixture struct{ calls atomic.Int32 }

func (f *fixture) Wordstat(_ context.Context, l *budget.Ledger, m budget.Method, _ []byte) ([]byte, *provider.Failure) {
	f.calls.Add(1)
	r, code := l.Reserve(m)
	if code != "" {
		return nil, &provider.Failure{Code: code}
	}
	r.Send()
	r.Settle(budget.Charged)
	switch m {
	case budget.Tree:
		return []byte(`{"regions":[{"id":"123","label":"Russia"}]}`), nil
	case budget.Distribution:
		return []byte(`{"results":[]}`), nil
	default:
		return []byte(`{"totalCount":"17","results":[{"phrase":"tea","count":"17"}],"associations":[]}`), nil
	}
}
func (f *fixture) RSS(context.Context, *budget.Ledger, string) ([]byte, *provider.Failure) {
	f.calls.Add(1)
	return []byte(`<rss><channel><item><title>tea</title></item></channel></rss>`), nil
}
func setup() (http.Handler, *fixture) {
	f := new(fixture)
	cfg := &config.Config{Agents: []config.AccessKey{{ID: "agent", Key: "test"}}}
	s := service.TopicsService{RSS: f}
	s.Client = f
	s.Now = func() time.Time { return time.Unix(1700000000, 0) }
	s.Config.Enabled = true
	s.Config.Markets = map[string]config.Region{"RU": {ID: "123", Label: "Russia"}}
	s.FeedConfig.Enabled = true
	s.FeedConfig.Markets = map[string]bool{"RU": true}
	return New(cfg, s), f
}

type result struct {
	Tools             []map[string]any
	StructuredContent json.RawMessage
	Content           []struct{ Text string }
	IsError           bool
	ProtocolVersion   string
}

func rpc(t *testing.T, h http.Handler, v, method, name, args string) result {
	t.Helper()
	info := map[string]string{"name": "fixture", "version": "1"}
	p := map[string]any{}
	if v == "2026-07-28" {
		p["_meta"] = map[string]any{mcp.MetaKeyProtocolVersion: v, mcp.MetaKeyClientInfo: info, mcp.MetaKeyClientCapabilities: map[string]any{}}
	}
	if name != "" {
		p["name"] = name
		p["arguments"] = json.RawMessage(args)
	}
	if method == "initialize" {
		p = map[string]any{"protocolVersion": v, "clientInfo": info, "capabilities": map[string]any{}}
	}
	msg := map[string]any{"jsonrpc": "2.0", "method": method, "params": p}
	if method != "notifications/initialized" {
		msg["id"] = 1
	}
	body, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/mcp", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer test")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("MCP-Protocol-Version", v)
	if v == "2026-07-28" {
		r.Header.Set("Mcp-Method", method)
		if name != "" {
			r.Header.Set("Mcp-Name", name)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if method == "notifications/initialized" && w.Code == 202 {
		return result{}
	}
	var response struct {
		ID     int
		Result result
		Error  json.RawMessage
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.ID != 1 || response.Error != nil {
		t.Fatalf("%s %s HTTP %d %.500s", method, name, w.Code, w.Body.String())
	}
	return response.Result
}

const metric = `{"market":"RU","phrases":["tea"],"window":"rolling_30d"}`

func TestProtocols(t *testing.T) {
	h, _ := setup()
	data, err := os.ReadFile("../../docs/discovery/2026-12-29-search-stat/contracts/tools.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct{ Tools []map[string]any }
	if err := json.Unmarshal(data, &contract); err != nil {
		t.Fatal(err)
	}
	var first string
	for _, v := range []string{"2025-11-25", "2026-07-28"} {
		if v == "2025-11-25" {
			if rpc(t, h, v, "initialize", "", "").ProtocolVersion != v {
				t.Fatal("version")
			}
			rpc(t, h, v, "notifications/initialized", "", "")
		}
		tools := rpc(t, h, v, "tools/list", "", "").Tools
		if len(tools) != 6 {
			t.Fatal(len(tools))
		}
		for _, want := range contract.Tools {
			found := false
			for _, got := range tools {
				if reflect.DeepEqual(got, want) {
					found = true
				}
			}
			if !found {
				t.Errorf("contract drift: %s", want["name"])
			}
		}
		r := rpc(t, h, v, "tools/call", "keyword_metrics", metric)
		var got service.MetricsResult
		if json.Unmarshal(r.StructuredContent, &got) != nil || got.Status != "ok" || got.MetricsData == nil || len(got.Rows) != 1 || got.Rows[0].Count30D == nil || *got.Rows[0].Count30D != 17 || got.Usage.Top != 1 || r.IsError || len(r.Content) != 1 || r.Content[0].Text != string(r.StructuredContent) {
			t.Fatalf("%+v %s", r.Content, r.StructuredContent)
		}
		if first != "" && first != string(r.StructuredContent) {
			t.Fatal("different results")
		}
		first = string(r.StructuredContent)
	}
}
func TestMissingWindowHint(t *testing.T) {
	h, f := setup()
	got := rpc(t, h, "2025-11-25", "tools/call", "keyword_metrics", `{"market":"RU","phrases":["tea"]}`)
	if !got.IsError || len(got.Content) != 1 || !strings.Contains(got.Content[0].Text, "window") || strings.Contains(got.Content[0].Text, "period") || f.calls.Load() != 0 {
		t.Fatal(got)
	}
}

func TestInvalid(t *testing.T) {
	h, f := setup()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/mcp", nil))
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
	for _, args := range []string{metric[:len(metric)-1] + `,"unknown":true}`, `{"market":"RU","phrases":[],"window":"rolling_30d"}`} {
		if !rpc(t, h, "2026-07-28", "tools/call", "keyword_metrics", args).IsError || f.calls.Load() != 0 {
			t.Fatal(args)
		}
	}
}

func TestRejectedHTTPRequests(t *testing.T) {
	h, f := setup()
	for _, tc := range []struct {
		method, contentType string
		status              int
	}{
		{"GET", "application/json", 405},
		{"DELETE", "application/json", 405},
		{"POST", "text/plain", 415},
	} {
		r := httptest.NewRequest(tc.method, "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"keyword_metrics","arguments":`+metric+`}}`))
		r.Header.Set("Authorization", "Bearer test")
		r.Header.Set("Content-Type", tc.contentType)
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("MCP-Protocol-Version", "2025-11-25")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || f.calls.Load() != 0 {
			t.Fatalf("%s: HTTP %d, provider calls %d", tc.method, w.Code, f.calls.Load())
		}
	}
}

func TestCancellationDuringStalledUploads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, f := setup()
		post := func(method string, body io.Reader) int {
			r := httptest.NewRequest("POST", "/mcp", body)
			r.Header.Set("Authorization", "Bearer test")
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "application/json, text/event-stream")
			r.Header.Set("MCP-Protocol-Version", "2026-07-28")
			r.Header.Set("Mcp-Method", method)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			return w.Code
		}
		// Leave every ordinary upload waiting for its first byte.
		reader, writer := io.Pipe()
		defer func() { _ = writer.Close() }()
		for range maxCalls {
			go post("tools/call", reader)
		}
		synctest.Wait()
		if got := post("tools/list", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)); got != http.StatusTooManyRequests {
			t.Fatalf("ordinary request during overload: HTTP %d", got)
		}
		body := `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`
		if got := post("notifications/cancelled", bytes.NewBufferString(body)); got != http.StatusAccepted || f.calls.Load() != 0 {
			t.Fatalf("cancellation during overload: HTTP %d, provider calls %d", got, f.calls.Load())
		}
	})
}

func TestRejectBatchBeforeDispatch(t *testing.T) {
	const call = `"method":"tools/call","params":{"name":"keyword_metrics","arguments":` + metric + `}`
	const batch = " \n" + `[{"jsonrpc":"2.0","id":1,` + call + `},{"jsonrpc":"2.0","id":2,` + call + `}]`
	for _, version := range []string{"", "2025-11-25", "2026-07-28"} {
		h, f := setup()
		r := httptest.NewRequest("POST", "/mcp", bytes.NewBufferString(batch))
		r.Header.Set("Authorization", "Bearer test")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if version != "" {
			r.Header.Set("MCP-Protocol-Version", version)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest || f.calls.Load() != 0 {
			t.Errorf("version %q: HTTP %d, provider calls %d", version, w.Code, f.calls.Load())
		}
	}
}

func TestIntegerLimits(t *testing.T) {
	h, _ := setup()
	for _, version := range []string{"2025-11-25", "2026-07-28"} {
		for _, tc := range []struct {
			limits string
			want   model.Code
		}{
			{`"budget_kopecks":2.0,"max_paid_calls":1e0`, ""},
			{`"budget_kopecks":0.0`, model.BudgetExhausted},
			{`"max_paid_calls":0e0`, model.CallLimit},
		} {
			args := metric[:len(metric)-1] + "," + tc.limits + "}"
			r := rpc(t, h, version, "tools/call", "keyword_metrics", args)
			var got service.Result
			if err := json.Unmarshal(r.StructuredContent, &got); err != nil {
				t.Errorf("%s %s: %v, content %v", version, tc.limits, err, r.Content)
				continue
			}
			if tc.want == "" {
				if got.Status != model.OK || got.Usage.PaidCalls != 1 || got.Usage.RemainingKopecks == nil || *got.Usage.RemainingKopecks != 0 {
					t.Errorf("%s %s: %+v", version, tc.limits, got)
				}
			} else if got.Status != model.Error || len(got.Issues) != 1 || got.Issues[0].Code != tc.want || got.Usage.PaidCalls != 0 {
				t.Errorf("%s %s: %+v", version, tc.limits, got)
			}
		}
	}
}

func TestRegionValidationSource(t *testing.T) {
	h, f := setup()
	for phrase, code := range map[string]model.Code{"  ": model.InvalidArgument, "!tea": model.UnsupportedMatch} {
		args := `{"market":"RU","level":"cities","phrase":"` + phrase + `"}`
		r := rpc(t, h, "2026-07-28", "tools/call", "keyword_regions", args)
		var got service.Result
		if err := json.Unmarshal(r.StructuredContent, &got); err != nil || got.Status != model.Error || len(got.Issues) != 1 ||
			got.Issues[0].Code != code || got.Issues[0].Source != model.Service || f.calls.Load() != 0 {
			t.Errorf("%q: %s, err=%v calls=%d", phrase, r.StructuredContent, err, f.calls.Load())
		}
	}
}

func TestHandlers(t *testing.T) {
	h, _ := setup()
	for _, tc := range []struct{ name, args, status string }{
		{"search_capabilities", `{"market":"RU"}`, "ok"},
		{"keyword_ideas", `{"market":"RU","seeds":["tea"]}`, "ok"},
		{"keyword_regions", `{"market":"RU","level":"cities","phrase":"tea"}`, "ok"},
		{"google_trending_now", `{"market":"RU"}`, "ok"},
		{"google_trending_now", `{"market":"RS"}`, "error"},
		{"topic_candidates", `{"market":"RU","seeds":["tea"],"history_limit":0}`, "partial"},
		{"keyword_metrics", metric[:len(metric)-1] + `,"max_paid_calls":0}`, "error"},
	} {
		r := rpc(t, h, "2026-07-28", "tools/call", tc.name, tc.args)
		var out struct{ Status string }
		if json.Unmarshal(r.StructuredContent, &out) != nil || out.Status != tc.status || r.IsError != (tc.status == "error") || len(r.Content) != 1 || r.Content[0].Text != string(r.StructuredContent) {
			t.Errorf("%s %+v", tc.name, r.Content)
		}
	}
}

func TestMalformedJSON(t *testing.T) {
	h, f := setup()
	for _, body := range []string{"", "{", "{} {}"} {
		r := httptest.NewRequest("POST", "/mcp", bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer test")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var msg struct {
			JSONRPC string
			ID      json.RawMessage
			Error   struct{ Code int }
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &msg) != nil || msg.JSONRPC != "2.0" || string(msg.ID) != "null" || msg.Error.Code != -32700 || f.calls.Load() != 0 {
			t.Errorf("bad parse response %d %s", w.Code, w.Body.String())
		}
	}
}

func TestProtocolRejections(t *testing.T) {
	h, f := setup()
	const accept = "application/json, text/event-stream"
	for _, tc := range []struct {
		version, method, id, accept string
		status, code                int
	}{
		{"2025-11-25", "example/unknown", `"lookup-123"`, accept, 200, -32601},
		{"2025-11-25", "example/unknown", `9007199254740993`, accept, 200, -32601},
		{"2025-11-25", "example/unknown", `"bad-accept"`, "text/plain", 400, 0},
		{"2025-11-25", "tools/call", `"no-params"`, accept, 200, -32602},
		{"2026-07-28", "tools/call", `9007199254740993`, accept, 200, -32602},
		{"2026-07-28", "tools/call", `"bad-accept"`, "text/plain", 400, 0},
	} {
		body := `{"jsonrpc":"2.0","id":` + tc.id + `,"method":"` + tc.method + `"}`
		r := httptest.NewRequest("POST", "/mcp", bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer test")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", tc.accept)
		r.Header.Set("MCP-Protocol-Version", tc.version)
		if tc.version == "2026-07-28" {
			r.Header.Set("Mcp-Method", tc.method)
			r.Header.Set("Mcp-Name", "keyword_metrics")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || f.calls.Load() != 0 {
			t.Errorf("id %s: HTTP %d, provider calls %d, body %s", tc.id, w.Code, f.calls.Load(), w.Body)
		}
		if tc.status == 200 {
			var msg struct {
				JSONRPC string
				ID      json.RawMessage
				Error   struct{ Code int }
			}
			if json.Unmarshal(w.Body.Bytes(), &msg) != nil || msg.JSONRPC != "2.0" || string(msg.ID) != tc.id || msg.Error.Code != tc.code {
				t.Errorf("id %s: want JSON-RPC %d, got %s", tc.id, tc.code, w.Body)
			}
		}
	}
}

func TestListFailures(t *testing.T) {
	for _, src := range []model.Source{model.Wordstat, model.GoogleTrendsRSS} {
		for _, code := range []model.Code{model.RateLimited, model.ProviderTimeout, model.ProviderUnavailable, model.Deadline, model.CallLimit, model.BudgetExhausted} {
			got := list[struct{}](nil, budget.New(nil, 0), "RU", src, nil, &provider.Failure{Code: code})
			i := got.Issues[0]
			if code == model.Deadline || code == model.CallLimit || code == model.BudgetExhausted {
				if i.Source != model.Service || i.Retryable {
					t.Errorf("%+v", i)
				}
			} else if !i.Retryable || i.Source != src {
				t.Errorf("%+v", i)
			}
		}
	}
}

type schemaNode struct {
	Description string
	Properties  map[string]*schemaNode
	Items       *schemaNode
	AnyOf       []*schemaNode
}

func (n *schemaNode) at(path string) *schemaNode {
	for name := range strings.SplitSeq(path, ".") {
		for n != nil && n.Properties == nil && n.Items != nil {
			n = n.Items
		}
		if n == nil {
			return nil
		}
		n = n.Properties[name]
	}
	return n
}

// An agent sees only these texts. Each one guards against a costly or false
// conclusion about the numbers.
func TestSchemaExplainsNumbers(t *testing.T) {
	var contract struct {
		Tools []struct {
			Name                      string
			InputSchema, OutputSchema *schemaNode
		}
	}
	if err := json.Unmarshal(schemas, &contract); err != nil {
		t.Fatal(err)
	}
	texts := map[string]map[string]string{
		"keyword_ideas":   {"items.count_30d": "Широкая"},
		"keyword_metrics": {"rows.count_30d": "expression"},
		"keyword_regions": {"items.count_30d": "match"},
		"topic_candidates": {
			"candidates.count_30d": "Широкая", "candidates.season_index": "peak_month", "candidates.peak_month": "null",
			"candidates.score": "одной группы", "coverage": "unverified", "coverage.found": " ", "coverage.admitted": " ",
			"coverage.history_attempted": " ", "coverage.history_complete": " ", "coverage.unverified": " ",
			"coverage.rss_read": "literal_only", "coverage.rss_selected": "trend_rankings",
		},
	}
	for _, tool := range contract.Tools {
		want := map[string]string{"issues.retryable": "cost_uncertain", "usage": "оценка", "usage.uncertain": "повтор"}
		for path, text := range texts[tool.Name] {
			want[path] = text
		}
		for path, text := range want {
			if n := tool.OutputSchema.at(path); n == nil || !strings.Contains(n.Description, text) {
				t.Errorf("%s: %s does not mention %q", tool.Name, path, text)
			}
		}
		if tool.Name == "keyword_metrics" {
			for _, text := range []string{"60", "2018-01-01"} {
				if n := tool.InputSchema.at("period"); !strings.Contains(n.Description, text) {
					t.Errorf("period does not mention %s", text)
				}
			}
		}
	}
}

// Clients may run a read-only tool without asking and repeat an idempotent one.
// Only the two free tools may be marked, the paid ones make no such promise.
func TestReadOnlyHints(t *testing.T) {
	h, _ := setup()
	free := map[string]bool{"search_capabilities": true, "google_trending_now": true}
	for _, v := range []string{"2025-11-25", "2026-07-28"} {
		for _, tool := range rpc(t, h, v, "tools/list", "", "").Tools {
			var want any
			if free[tool["name"].(string)] {
				want = map[string]any{"readOnlyHint": true, "idempotentHint": false}
			}
			if !reflect.DeepEqual(tool["annotations"], want) {
				t.Errorf("%s %v: annotations %v, want %v", v, tool["name"], tool["annotations"], want)
			}
		}
	}
}
