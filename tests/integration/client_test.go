package integration

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"testing"

	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func testServer(t *testing.T, fn transport, disabled bool) *httptest.Server {
	if disabled {
		fn = func(*http.Request) (*http.Response, error) {
			t.Error("disabled provider was called")
			return response("{}"), nil
		}
	}
	s := fixture(t, fn)
	s.FeedConfig.Markets["RS"] = true
	s.Config.Enabled = !disabled
	s.FeedConfig.Enabled = !disabled
	cfg := &config.Config{Agents: []config.AccessKey{{ID: "sdk", Key: "sdk-test"}, {ID: "http", Key: "http-test"}}}
	srv := httptest.NewTLSServer(mcpserver.New(cfg, s))
	t.Cleanup(srv.Close)
	return srv
}

func connect(t *testing.T, s *httptest.Server) *mcp.ClientSession {
	t.Helper()
	const version = "2025-11-25"
	client := mcp.NewClient(&mcp.Implementation{Name: "integration", Version: "1"}, nil)
	httpClient := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		req := r.Clone(r.Context())
		req.Header.Set("Authorization", "Bearer sdk-test")
		return s.Client().Transport.RoundTrip(req)
	})}
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: s.URL + "/mcp", HTTPClient: httpClient, DisableStandaloneSSE: true}, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	if session.InitializeResult().ProtocolVersion != version {
		t.Fatal("unexpected negotiated version")
	}
	return session
}

// Exercise the sessionless profile independently of the SDK codec.
func rawRPC(t *testing.T, s *httptest.Server, name string, args object) object {
	t.Helper()
	const version = "2026-07-28"
	method := "tools/list"
	params := object{"_meta": object{"io.modelcontextprotocol/protocolVersion": version, "io.modelcontextprotocol/clientInfo": object{"name": "raw", "version": "1"}, "io.modelcontextprotocol/clientCapabilities": object{}}}
	if name != "" {
		method = "tools/call"
		params["name"] = name
		params["arguments"] = args
	}
	body, err := json.Marshal(object{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), "POST", s.URL+"/mcp", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer http-test")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", version)
	req.Header.Set("Mcp-Method", method)
	if name != "" {
		req.Header.Set("Mcp-Name", name)
	}
	resp, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var msg struct {
		JSONRPC string
		ID      int
		Result  object
		Error   object
	}
	if err := json.NewDecoder(resp.Body).Decode(&msg); err != nil || resp.StatusCode != 200 || msg.ID != 1 || msg.JSONRPC != "2.0" || msg.Error != nil || msg.Result == nil {
		t.Fatalf("HTTP %d: %v %+v", resp.StatusCode, err, msg)
	}
	return msg.Result
}

func readJSON(t *testing.T, path string, out any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, out); err != nil {
		t.Fatal(err)
	}
}
func asObject(t *testing.T, v any) object {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out object
	if err = json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func checkRegistry(t *testing.T, c *mcp.ClientSession, s *httptest.Server, want []object) {
	list, err := c.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range []object{asObject(t, list), rawRPC(t, s, "", nil)} {
		tools := result["tools"].([]any)
		if len(tools) != len(want) || result["nextCursor"] != nil {
			t.Fatal("unexpected list size or cursor")
		}
		byName := map[any]any{}
		for _, tool := range tools {
			byName[tool.(object)["name"]] = tool
		}
		for _, w := range want {
			if !reflect.DeepEqual(byName[w["name"]], w) {
				t.Errorf("schema mismatch: %s", w["name"])
			}
		}
	}
}

func validContent(r object) bool {
	data, ok := r["structuredContent"].(object)
	if !ok {
		return false
	}
	items, ok := r["content"].([]any)
	if !ok || len(items) != 1 {
		return false
	}
	item, _ := items[0].(object)
	text, _ := item["text"].(string)
	var parsed object
	status, _ := data["status"].(string)
	issues, ok := data["issues"].([]any)
	if !ok || (status != "ok" && status != "partial" && status != "error") || (status != "ok" && len(issues) == 0) {
		return false
	}
	failed, boolean := r["isError"].(bool)
	if _, present := r["isError"]; present && !boolean {
		return false
	}
	return item["type"] == "text" && json.Unmarshal([]byte(text), &parsed) == nil && reflect.DeepEqual(data, parsed) && failed == (data["status"] == "error")
}
func checked(t *testing.T, r object) object {
	t.Helper()
	if !validContent(r) {
		t.Fatalf("invalid tool response: %.500v", r)
	}
	return r["structuredContent"].(object)
}
func sdkCall(t *testing.T, c *mcp.ClientSession, name string, args object) object {
	t.Helper()
	r, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return checked(t, asObject(t, r))
}
func rawCall(t *testing.T, s *httptest.Server, name string, args object) object {
	t.Helper()
	return checked(t, rawRPC(t, s, name, args))
}

func checkInvalidField(t *testing.T, c *mcp.ClientSession, s *httptest.Server) {
	args := object{"market": "RU", "unknown": true}
	const name = "search_capabilities"
	r, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || !r.IsError {
		t.Fatalf("SDK invalid field: %v %v", r, err)
	}
	if rawRPC(t, s, name, args)["isError"] != true {
		t.Fatal("HTTP accepted extra field")
	}
}

func TestAC024_2_ResponseShape(t *testing.T) {
	r := object{"structuredContent": object{"status": "ok", "issues": []any{}}, "content": []any{object{"type": "text", "text": `{"status":"error"}`}}}
	if validContent(r) {
		t.Fatal("accepted contradictory text")
	}
}

func TestAC024_2_Coverage(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/go", []byte("#!/bin/sh\nif [ \"$1\" = tool ]; then echo \"total: (statements) $PERCENT\"; fi\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	for percent, pass := range map[string]bool{"80.0%": true, "79.9%": false, "": false, "90junk%": false} {
		t.Setenv("PERCENT", percent)
		out, err := exec.Command("sh", "../../scripts/coverage.sh").CombinedOutput()
		if (err == nil) != pass {
			t.Errorf("%q: %v %s", percent, err, out)
		}
	}
}

func TestREADME(t *testing.T) {
	doc, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := bytes.Cut(doc, []byte("## Примеры вызовов\n"))
	if !ok {
		t.Fatal("missing README examples")
	}
	_, rest, ok = bytes.Cut(rest, []byte("```json\n"))
	body, _, closed := bytes.Cut(rest, []byte("\n```"))
	var calls []struct {
		Name      string
		Arguments object
	}
	if !ok || !closed || json.Unmarshal(body, &calls) != nil || len(calls) != 3 {
		t.Fatal("expected three tools/call examples")
	}
	for _, tc := range []struct {
		name         string
		index        int
		status, code string
	}{
		{"exact", 0, "ok", ""},
		{"missing", 0, "partial", "no_exact_match"},
		{"topics", 1, "ok", ""},
		{"zero", 2, "error", "budget_exhausted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fn := vectorTransport(object{"issues": []any{object{"code": tc.code}}})
			if tc.name == "zero" {
				fn = func(*http.Request) (*http.Response, error) { t.Error("unexpected request"); return response("{}"), nil }
			}
			call := calls[tc.index]
			got := rawCall(t, testServer(t, fn, false), call.Name, call.Arguments)
			if got["status"] != tc.status || issueCode(got) != tc.code {
				t.Fatal(got)
			}
			usage := got["usage"].(object)
			switch tc.index {
			case 0:
				row := got["rows"].([]any)[0].(object)
				var count any
				if tc.name == "exact" {
					count = float64(810)
				}
				if row["expression"] != `"[!мобильный !интернет]"` || row["count_30d"] != count || usage["estimated_kopecks"] != float64(2) {
					t.Fatal(got)
				}
			case 1:
				if len(got["candidates"].([]any)) == 0 || usage["estimated_kopecks"].(float64) > 6 || usage["paid_calls"].(float64) > 3 {
					t.Fatal(got)
				}
			case 2:
				if usage["estimated_kopecks"] != float64(0) {
					t.Fatal(got)
				}
			}
		})
	}
}
