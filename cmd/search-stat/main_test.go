package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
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

func setup(ctx context.Context, f *fake, buf *bytes.Buffer) *http.Server {
	cfg := &config.Config{Agents: []config.AccessKey{{ID: "a", Key: "private-key"}}}
	cfg.Wordstat.Enabled = true
	cfg.Wordstat.Markets = map[string]config.Region{"RU": {ID: "1", Label: "Russia"}}
	return newServer(ctx, cfg, f, buf)
}
func request(h http.Handler, body string) int {
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer private-key")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("MCP-Protocol-Version", "2025-11-25")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

const ideas = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"keyword_ideas","arguments":{"market":"RU","seeds":["private-phrase","other"]}}}`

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
	done := make(chan int, 16)
	for range 16 {
		go func() { done <- request(s.Handler, ideas) }()
	}
	for range 16 {
		select {
		case <-f.started:
		case code := <-done:
			t.Fatal("early return", code)
		case <-time.After(3 * time.Second):
			t.Fatal("no dispatch")
		}
	}
	if request(s.Handler, ideas) != 429 {
		t.Fatal("overload")
	}
	cancel()
	for range 16 {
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
