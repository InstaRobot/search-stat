package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/mcpserver"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func checkClose(t *testing.T, c io.Closer) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Error(err)
	}
}

func testServer(t *testing.T, fn transport, disabled bool) *httptest.Server {
	srv := httptest.NewTLSServer(testHandler(t, fn, disabled))
	t.Cleanup(srv.Close)
	return srv
}

func testHandler(t *testing.T, fn transport, disabled bool) http.Handler {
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
	return mcpserver.New(cfg, s)
}

func connect(t *testing.T, s *httptest.Server) *mcp.ClientSession {
	t.Helper()
	return connectVersion(t, s, "2025-11-25", nil)
}

func connectVersion(t *testing.T, s *httptest.Server, version string, opts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "integration", Version: "1"}, opts)
	return connectClient(t, s, version, client)
}

func connectClient(t *testing.T, s *httptest.Server, version string, client *mcp.Client) *mcp.ClientSession {
	t.Helper()
	httpClient := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Mcp-Method") == "subscriptions/listen" {
			t.Error("SDK opened a background subscription for a static tool list")
		}
		req := r.Clone(r.Context())
		req.Header.Set("Authorization", "Bearer sdk-test")
		return s.Client().Transport.RoundTrip(req)
	})}
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: s.URL + "/mcp", HTTPClient: httpClient, DisableStandaloneSSE: true}, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkClose(t, session) })
	if session.InitializeResult().ProtocolVersion != version {
		t.Fatal("unexpected negotiated version")
	}
	return session
}

func TestUnknownMethodKeepsSession(t *testing.T) {
	const method = "example/unknown"
	s := testServer(t, nil, true)
	for _, version := range []string{"2025-11-25", "2026-07-28"} {
		t.Run(version, func(t *testing.T) {
			client := mcp.NewClient(&mcp.Implementation{Name: "integration", Version: "1"}, nil)
			if err := mcp.AddSendingCustomMethod[*mcp.ListToolsParams, *mcp.ListToolsResult](client, method); err != nil {
				t.Fatal(err)
			}
			session := connectClient(t, s, version, client)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			_, err := mcp.CallCustomMethod[*mcp.ListToolsParams, *mcp.ListToolsResult](ctx, session, method, &mcp.ListToolsParams{})
			if rpcErr, ok := errors.AsType[*jsonrpc.Error](err); !ok || rpcErr.Code != -32601 {
				t.Errorf("unknown method: got %v, want JSON-RPC -32601", err)
			}
			if list, err := session.ListTools(ctx, nil); err != nil || len(list.Tools) != 6 {
				t.Fatalf("tools/list after unknown method: %v, %v", list, err)
			}
		})
	}
}

func TestMissingParamsKeepsSession(t *testing.T) {
	session := connect(t, testServer(t, nil, true))
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	err := session.SetLoggingLevel(ctx, nil) //nolint:staticcheck // SA1019: exercise the legacy 2025-11-25 method with missing params.
	if rpcErr, ok := errors.AsType[*jsonrpc.Error](err); !ok || rpcErr.Code != -32602 {
		t.Errorf("missing params: got %v, want JSON-RPC -32602", err)
	}
	if list, err := session.ListTools(ctx, nil); err != nil || len(list.Tools) != 6 {
		t.Fatalf("tools/list after missing params: %v, %v", list, err)
	}
}

func TestStaticToolList(t *testing.T) {
	s := testServer(t, nil, true)
	const version = "2026-07-28"
	session := connectVersion(t, s, version, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {},
	})
	if tools := session.InitializeResult().Capabilities.Tools; tools == nil || tools.ListChanged {
		t.Errorf("unexpected tool capabilities: %+v", tools)
	}
	if list, err := session.ListTools(t.Context(), nil); err != nil || len(list.Tools) != 6 {
		t.Fatalf("tools/list: %v, %v", list, err)
	}

	// Even an explicit listen must finish without waiting for the client to disconnect.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	req := rawRequest(t, s, "subscriptions/listen", object{"notifications": object{"toolsListChanged": true}})
	resp, err := s.Client().Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, resp.Body)
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 || !bytes.Contains(data, []byte(`"result"`)) || bytes.Contains(data, []byte(`"toolsListChanged":true`)) {
		t.Fatalf("listen HTTP %d: %v, %s", resp.StatusCode, err, data)
	}
}

// Exercise the sessionless profile independently of the SDK codec.
func rawRequest(t *testing.T, s *httptest.Server, method string, params object) *http.Request {
	t.Helper()
	const version = "2026-07-28"
	params["_meta"] = object{"io.modelcontextprotocol/protocolVersion": version, "io.modelcontextprotocol/clientInfo": object{"name": "raw", "version": "1"}, "io.modelcontextprotocol/clientCapabilities": object{}}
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
	return req
}

func rawRPC(t *testing.T, s *httptest.Server, name string, args object) object {
	t.Helper()
	method := "tools/list"
	params := object{}
	if name != "" {
		method = "tools/call"
		params["name"] = name
		params["arguments"] = args
	}
	req := rawRequest(t, s, method, params)
	if name != "" {
		req.Header.Set("Mcp-Name", name)
	}
	resp, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, resp.Body)
	var msg struct {
		JSONRPC string
		ID      int
		Result  json.RawMessage
		Error   object
	}
	if err := json.NewDecoder(resp.Body).Decode(&msg); err != nil || resp.StatusCode != 200 || msg.ID != 1 || msg.JSONRPC != "2.0" || msg.Error != nil || msg.Result == nil {
		t.Fatalf("HTTP %d: %v %+v", resp.StatusCode, err, msg)
	}
	if len(msg.Result) > 4<<20 {
		t.Fatalf("%s: wire result is %d bytes, exceeds 4 MiB", name, len(msg.Result))
	}
	var result object
	if err := json.Unmarshal(msg.Result, &result); err != nil || result == nil {
		t.Fatalf("invalid result: %v", err)
	}
	return result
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

var outputSchemas = sync.OnceValues(func() (map[string]*jsonschema.Resolved, error) {
	b, err := os.ReadFile(contracts + "tools.json")
	if err != nil {
		return nil, err
	}
	var registry struct {
		Tools []struct {
			Name         string
			OutputSchema jsonschema.Schema
		}
	}
	if err := json.Unmarshal(b, &registry); err != nil {
		return nil, err
	}
	schemas := make(map[string]*jsonschema.Resolved)
	for _, tool := range registry.Tools {
		s, err := tool.OutputSchema.Resolve(nil)
		if err != nil {
			return nil, err
		}
		schemas[tool.Name] = s
	}
	return schemas, nil
})

func validContent(t *testing.T, name string, r object) bool {
	data, ok := r["structuredContent"].(object)
	if !ok {
		return false
	}
	schemas, err := outputSchemas()
	if err != nil || schemas[name] == nil {
		t.Fatalf("output schema %s: %v", name, err)
	}
	if schemas[name].Validate(data) != nil {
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
func checked(t *testing.T, name string, r object) object {
	t.Helper()
	if !validContent(t, name, r) {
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
	return checked(t, name, asObject(t, r))
}
func rawCall(t *testing.T, s *httptest.Server, name string, args object) object {
	t.Helper()
	return checked(t, name, rawRPC(t, s, name, args))
}

func checkInvalidField(t *testing.T, c *mcp.ClientSession, s *httptest.Server, name string, args object) {
	r, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || !r.IsError {
		t.Fatalf("SDK invalid field: %v %v", r, err)
	}
	if rawRPC(t, s, name, args)["isError"] != true {
		t.Fatal("HTTP accepted extra field")
	}
}

func TestAC024_2_ResponseShape(t *testing.T) {
	data := object{"market": "RU", "retrieved_at": "2026-12-29T17:00:00Z", "status": "error", "issues": []any{object{"code": "not_configured", "source": "service", "index": nil, "retryable": false, "message": "Disabled"}}}
	item := object{"type": "text"}
	r := object{"isError": true, "structuredContent": data, "content": []any{item}}
	check := func(want bool) {
		t.Helper()
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		item["text"] = string(b)
		if validContent(t, "keyword_metrics", r) != want {
			t.Fatalf("unexpected validation for %v", data)
		}
	}
	check(false) // Identical copies, but missing usage.
	data["usage"] = asObject(t, budget.New(nil, 0).Usage())
	check(true)
	item["text"] = `{"status":"ok"}`
	if validContent(t, "keyword_metrics", r) {
		t.Fatal("accepted contradictory text")
	}
}

func TestAC024_2_Coverage(t *testing.T) {
	dir := t.TempDir()
	const stub = `#!/bin/sh
if [ "$1" = tool ]; then
    echo "total: (statements) $PERCENT"
    exit 0
fi
for arg in "$@"; do
    case "$arg" in
        -coverprofile=*) cat >"${arg#*=}" <<EOF
mode: set
p/file.go:1.1,2.1 $COVERED 0
p/file.go:3.1,4.1 $((2500-COVERED)) 0
p/file.go:1.1,2.1 $COVERED 1
EOF
        ;;
    esac
done
`
	if err := os.WriteFile(dir+"/go", []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	for _, tc := range []struct {
		covered, percent string
		pass             bool
	}{
		{"2000", "80.0%", true},
		{"1999", "80.0%", false},
		{"1998", "79.9%", false},
		{"2000", "", false},
		{"2000", "90junk%", false},
	} {
		t.Setenv("COVERED", tc.covered)
		t.Setenv("PERCENT", tc.percent)
		out, err := exec.Command("sh", "../../scripts/coverage.sh").CombinedOutput()
		if (err == nil) != tc.pass {
			t.Errorf("%+v: %v %s", tc, err, out)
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
		{"missing", 0, "partial", "missing_count"},
		{"topics", 1, "ok", ""},
		{"zero", 2, "error", "budget_exhausted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fn := vectorTransport(tc.code)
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

// The Dokploy template and the text under it once disagreed twelvefold.
func TestREADMEDefaultBudget(t *testing.T) {
	doc, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := bytes.Cut(doc, []byte("MCP_AUTH_TOKEN=\n"))
	_, value, found := bytes.Cut(section, []byte("\nDEFAULT_BUDGET_KOPECKS="))
	value, _, _ = bytes.Cut(value, []byte("\n"))
	kopecks, err := strconv.Atoi(string(value))
	if !ok || !found || err != nil {
		t.Fatal("missing budget in the Dokploy template", err)
	}
	if want := fmt.Sprintf("агент без своего бюджета получает %d,%02d ₽ на вызов", kopecks/100, kopecks%100); !bytes.Contains(section, []byte(want)) {
		t.Errorf("README does not say %q", want)
	}
}
