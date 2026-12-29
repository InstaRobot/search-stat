package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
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
