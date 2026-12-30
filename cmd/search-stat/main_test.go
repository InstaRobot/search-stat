package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/provider"
)

type fake struct {
	calls   atomic.Int32
	started chan struct{}
}

func (f *fake) Wordstat(ctx context.Context, _ *budget.Ledger, _ budget.Method, _ []byte) ([]byte, *provider.Failure) {
	f.calls.Add(1)
	f.started <- struct{}{}
	<-ctx.Done()
	return nil, &provider.Failure{Code: "deadline"}
}
func (f *fake) RSS(context.Context, *budget.Ledger, string) ([]byte, *provider.Failure) {
	panic("unexpected RSS")
}

func setup(ctx context.Context, f client, buf *bytes.Buffer) *http.Server {
	cfg := &config.Config{Agents: []config.AccessKey{{ID: "a", Key: "private-key"}}}
	cfg.Wordstat.Enabled = true
	cfg.Wordstat.Markets = map[string]config.Region{"RU": {ID: "1", Label: "Russia"}}
	return newServer(ctx, cfg, f, buf)
}
func request(h http.Handler, body string) int {
	return requestBody(h, strings.NewReader(body))
}
func requestBody(h http.Handler, body io.Reader) int {
	return recorded(h, body).Code
}
func recorded(h http.Handler, body io.Reader) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/mcp", body)
	r.Header.Set("Authorization", "Bearer private-key")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("MCP-Protocol-Version", "2025-11-25")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

const ideas = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"keyword_ideas","arguments":{"market":"RU","seeds":["private-phrase","other"]}}}`

type stoppingClient struct {
	*fake
	t *testing.T
}

func (f stoppingClient) Wordstat(ctx context.Context, l *budget.Ledger, m budget.Method, _ []byte) ([]byte, *provider.Failure) {
	if m == budget.Tree {
		return []byte(`{"regions":[{"id":"1","label":"Russia"}]}`), nil
	}
	r, _ := l.Reserve(m)
	r.Send()
	r.Settle(budget.Charged)
	if limit, ok := ctx.Deadline(); !ok || time.Until(limit) > 50*time.Second {
		f.t.Error("provider deadline must be at most 50 seconds")
	}
	if f.calls.Add(1) == 1 {
		return []byte(`{"results":[{"phrase":"saved","count":"9"}]}`), nil
	}
	close(f.started)
	<-ctx.Done()
	return nil, &provider.Failure{Code: "deadline"}
}

func TestShutdownDeliversUsage(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := stoppingClient{t: t, fake: &fake{started: make(chan struct{})}}
	var log bytes.Buffer
	h := setup(ctx, f, &log).Handler
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- recorded(h, strings.NewReader(ideas)) }()
	select {
	case <-f.started:
	case <-time.After(3 * time.Second):
		t.Fatal("second call not started")
	}
	cancel()
	select {
	case w := <-done:
		b := w.Body.String()
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) || !strings.Contains(b, `"status":"partial"`) || !strings.Contains(b, `"paid_calls":2`) || !strings.Contains(b, `"phrase":"saved"`) || f.calls.Load() != 2 || !strings.Contains(log.String(), `"estimated_kopecks":4`) || !strings.Contains(log.String(), `"agent_index":1`) {
			t.Fatal(w.Code, b, log.String(), f.calls.Load())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown blocked")
	}
}
func TestStartupWarnings(t *testing.T) {
	t.Setenv("SEARCH_STAT_CONFIG", "/never-print-this")
	t.Setenv("MAX_BUDGET_KOPECKS", "123457")
	cfg := &config.Config{Agents: []config.AccessKey{{ID: "secret-id", Key: "tiny"}}}
	cfg.Wordstat.Enabled = true
	var b bytes.Buffer
	newServer(t.Context(), cfg, new(fake), &b)
	for _, field := range []string{"short_agent_token", "wordstat_limits_missing", "environment_limits_ignored"} {
		if !strings.Contains(b.String(), field) {
			t.Error("missing warning", field)
		}
	}
	for _, private := range []string{"secret-id", "tiny", "123457", "never-print-this"} {
		if strings.Contains(b.String(), private) {
			t.Error("sensitive warning")
		}
	}
}

func TestOtherAgentKeepsASlot(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := &fake{started: make(chan struct{}, 16)}
	cfg := &config.Config{Agents: []config.AccessKey{{ID: "a", Key: "private-key"}, {ID: "b", Key: "another-key"}}}
	cfg.Wordstat.Enabled = true
	cfg.Wordstat.Markets = map[string]config.Region{"RU": {ID: "1", Label: "Russia"}}
	h := newServer(ctx, cfg, f, io.Discard).Handler
	done := make(chan struct{}, 15)
	for range 15 {
		go func() { request(h, ideas); done <- struct{}{} }()
	}
	for range 15 {
		select {
		case <-f.started:
		case <-time.After(3 * time.Second):
			t.Fatal("missing request")
		}
	}
	// Use a quick tools/list to avoid blocking even with a broken limiter.
	list := `{"jsonrpc":"2.0","method":"tools/list","id":17,"params":{}}`
	if request(h, list) != 429 {
		t.Error("one agent could occupy every slot")
	}
	other := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer another-key")
		h.ServeHTTP(w, r)
	})
	if request(other, list) != 200 {
		t.Error("last slot unavailable to other agent")
	}
	cancel()
	for range 15 {
		<-done
	}
}

func TestHealth(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := new(fake)
	s := setup(ctx, f, new(bytes.Buffer))
	if s.ReadHeaderTimeout != 5*time.Second || s.WriteTimeout < 60*time.Second || s.ReadTimeout == 0 || s.IdleTimeout == 0 {
		t.Fatal("timeouts")
	}
	check := func(path string, want int) {
		w := httptest.NewRecorder()
		s.Handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want || w.Body.Len() == 0 {
			t.Fatal(path, w.Code)
		}
	}
	check("/live", 200)
	check("/ready", 200)
	if request(s.Handler, strings.Repeat(" ", 256*1024+1)) != 413 {
		t.Fatal("body limit")
	}
	cancel()
	check("/ready", 503)
	if request(s.Handler, ideas) != 503 || f.calls.Load() != 0 {
		t.Fatal("unexpected dispatch")
	}
}

func TestShutdownAndCapacity(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := &fake{started: make(chan struct{}, 32)}
	var buf bytes.Buffer
	s := setup(ctx, f, &buf)
	done := make(chan string, 16)
	const target = "9007199254740993"
	const slowTarget = "2"
	for i := range 16 {
		id := "1"
		switch i {
		case 0:
			id = target
		case 1:
			id = slowTarget
		}
		go func() {
			request(s.Handler, strings.Replace(ideas, `"id":1`, `"id":`+id, 1))
			done <- id
		}()
	}
	for range 16 {
		select {
		case <-f.started:
		case id := <-done:
			t.Fatal("early return", id)
		case <-time.After(3 * time.Second):
			t.Fatal("no dispatch")
		}
	}
	if request(s.Handler, ideas) != 429 {
		t.Fatal("overload")
	}
	notification := func(id string) string {
		return `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":` + id + `}}`
	}
	waitFor := func(want string) {
		t.Helper()
		select {
		case id := <-done:
			if id != want {
				t.Fatalf("cancelled %s, want %s", id, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("cancellation of %s did not release a slot", want)
		}
	}
	// The duplicate ID is ambiguous and must not interrupt another call.
	if status := request(s.Handler, notification("1")); status != 202 {
		t.Fatalf("ambiguous cancellation: HTTP %d", status)
	}
	// Hold one cancellation open before EOF. The other must take effect
	// while all 16 calls are running and the first body is still being read.
	reader, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	slow := make(chan int, 1)
	go func() {
		defer func() { _ = reader.Close() }()
		slow <- requestBody(s.Handler, reader)
	}()
	if _, err := io.WriteString(writer, notification(slowTarget)); err != nil {
		t.Fatal(err)
	}
	if status := request(s.Handler, notification(target)); status != 202 {
		t.Fatalf("overlapping cancellation: HTTP %d", status)
	}
	waitFor(target)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if status := <-slow; status != 202 {
		t.Fatalf("slow cancellation: HTTP %d", status)
	}
	waitFor(slowTarget)
	if request(s.Handler, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`) != 200 {
		t.Fatal("slot still busy")
	}
	cancel()
	for range 14 {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("not canceled")
		}
	}
	if f.calls.Load() != 16 {
		t.Fatal(f.calls.Load())
	}
	if strings.Contains(buf.String(), "private-") || !strings.Contains(buf.String(), "request_id") {
		t.Fatal("unsafe or missing log")
	}
}

func configFile(t *testing.T, listen string) {
	t.Helper()
	dir := t.TempDir()
	for name, data := range map[string]string{
		"key":         "0123456789abcdef0123456789abcdef",
		"config.json": `{"listen":"` + listen + `","agents":[{"id":"a","key_file":"key"}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("SEARCH_STAT_CONFIG", filepath.Join(dir, "config.json"))
}

func TestHealthcheckCommand(t *testing.T) {
	ready := true
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/ready" || !ready {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	addr := s.Listener.Addr().String()
	check := func(name string, want int) {
		t.Helper()
		var b bytes.Buffer
		text := ""
		if want != 0 {
			text = "{\"status\":\"unhealthy\"}\n"
		}
		if got := run([]string{"healthcheck"}, &b); got != want || b.String() != text {
			t.Errorf("%s: exit %d, output %q", name, got, b.String())
		}
	}
	configFile(t, addr)
	check("ready", 0)
	// Replacing a key takes effect at the next start. The running server is fine.
	if err := os.Remove(filepath.Join(filepath.Dir(os.Getenv("SEARCH_STAT_CONFIG")), "key")); err != nil {
		t.Fatal(err)
	}
	check("removed key", 0)
	_, port, _ := net.SplitHostPort(addr)
	configFile(t, "0.0.0.0:"+port)
	check("wildcard address", 0)
	ready = false
	check("stopping", 1)
	s.Close()
	check("not running", 1)
	t.Setenv("SEARCH_STAT_CONFIG", "missing.json")
	check("unreadable configuration", 1)
}

func TestAddressInUse(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	configFile(t, busy.Addr().String())
	var b bytes.Buffer
	if code := run(nil, &b); code != 1 || b.String() != "{\"status\":\"address_in_use\"}\n" {
		t.Fatalf("exit %d, output %q", code, b.String())
	}
}
