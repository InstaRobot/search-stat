package integration

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/access"
	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestConcurrentAgents(t *testing.T) {
	rss, tree := newBarrier(2), newBarrier(4)
	defer rss.release()
	defer tree.release()
	f := fixture(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/trending/rss":
			rss.hold(r.Context())
		case "/v2/wordstat/getRegionsTree":
			tree.hold(r.Context())
		}
		return normal(r)
	})
	type result struct {
		term string
		out  service.TopicsResult
	}
	results := make(chan result, 4)
	for _, term := range []string{"чай", "кофе", "чай", "кофе"} {
		go func() {
			in := topics("основа")
			in.IncludeGoogleTrends = true
			in.TrendFilter.Language = "ru"
			in.TrendFilter.Include = []string{term}
			funds := int64(4)
			if term == "кофе" {
				funds = 6
			}
			results <- result{term, f.TopicCandidates(t.Context(), budget.New(&funds, 3), in)}
		}()
	}
	// Probe saturated slots through a separate client to verify process-wide limits.
	probe := fixture(t, normal)
	rss.wait(t)
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	l := budget.New(nil, 1)
	_, fail := probe.RSS.RSS(ctx, l, "RU")
	if fail == nil || fail.Code != model.Deadline || l.Usage().RSS != 0 {
		t.Fatal(fail, l.Usage())
	}
	rss.release()
	tree.wait(t)
	ctx2, stop := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer stop()
	l = budget.New(new(int64(2)), 1)
	_, fail = probe.Client.Wordstat(ctx2, l, budget.Top, []byte("{}"))
	if fail == nil || fail.Code != model.Deadline || l.Usage().PaidCalls != 0 || *l.Usage().RemainingKopecks != 2 {
		t.Fatal(fail, l.Usage())
	}
	reservation, code := l.Reserve(budget.Top)
	if code != "" || !reservation.Release() {
		t.Fatal("lost paid slot", code)
	}
	tree.release()
	for range 4 {
		r := <-results
		out := r.out
		want := []string{"основа", r.term + " один"}
		if r.term == "кофе" {
			want = append(want, "кофе два")
		}
		u := out.Usage
		if out.Status != model.OK || u.RSS != 1 || u.Tree != 1 || u.Top != len(want) || u.EstimatedKopecks != int64(2*len(want)) || *u.RemainingKopecks != 0 {
			t.Fatalf("%s: %+v %+v", r.term, out, out.TopicsData)
		}
		var got []string
		for _, row := range out.Candidates {
			got = append(got, row.Phrase)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) || out.Coverage.RSSSelected != len(want)-1 {
			t.Fatalf("%s: candidates %v, want %v, coverage %+v", r.term, got, want, out.Coverage)
		}
	}
}

func TestConcurrentMCPBudgets(t *testing.T) {
	var arrived atomic.Int32
	both := make(chan struct{})
	s := testServer(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v2/wordstat/getRegionsTree" {
			if arrived.Add(1) == 2 {
				close(both)
			}
			select {
			case <-both:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}
		return normal(r)
	}, false)
	c := connect(t, s)
	const tool = "topic_candidates"
	args := func(term string, funds, calls int) object {
		return object{
			"market": "RU", "seeds": []string{"основа"}, "include_google_trends": true,
			"rankings": []string{"popular"}, "max_depth": 1, "budget_kopecks": funds, "max_paid_calls": calls,
			"trend_filter": object{"language": "ru", "include": []string{term}},
		}
	}
	var sdk *mcp.CallToolResult
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		sdk, err = c.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args("чай", 5, 2)})
	}()
	raw := rawCall(t, s, tool, args("кофе", 6, 3))
	<-done
	if err != nil {
		t.Fatal(err)
	}
	check := func(out object, want []string, remaining float64) {
		t.Helper()
		u := out["usage"].(object)
		if out["status"] != "ok" || u["paid_calls"] != float64(len(want)) || u["estimated_kopecks"] != float64(2*len(want)) ||
			u["remaining_kopecks"] != remaining || u["tree"] != float64(1) || u["rss"] != float64(1) {
			t.Fatalf("unexpected outcome: %v", out)
		}
		var got []string
		for _, row := range out["candidates"].([]any) {
			got = append(got, row.(object)["phrase"].(string))
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	check(checked(t, tool, asObject(t, sdk)), []string{"основа", "чай один"}, 1)
	check(raw, []string{"основа", "кофе один", "кофе два"}, 0)
}

func TestExplicitCancellationStopsPaidCalls(t *testing.T) {
	first := newBarrier(2)
	counts := map[string]*atomic.Int32{"sdk": {}, "http": {}}
	s := testServer(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v2/wordstat/topRequests" {
			if counts[access.AgentID(r.Context())].Add(1) == 1 {
				first.hold(r.Context())
			}
		}
		return normal(r)
	}, false)
	defer first.release()
	done := make(chan error, 2)
	for agent := range counts {
		// Keep both POSTs open with the same numeric JSON-RPC ID.
		req := rawRequest(t, s, "tools/call", object{"name": "keyword_ideas", "arguments": object{
			"market": "RU", "seeds": []string{"tea", "coffee"},
		}})
		req.Header.Set("Mcp-Name", "keyword_ideas")
		req.Header.Set("Authorization", "Bearer "+agent+"-test")
		go func() {
			resp, err := s.Client().Do(req)
			if err == nil {
				err = resp.Body.Close()
			}
			done <- err
		}()
	}
	first.wait(t)
	notify := func(agent, params, method string, want int) {
		t.Helper()
		body := `{"jsonrpc":"2.0","method":"notifications/cancelled","params":` + params + `}`
		req, err := http.NewRequestWithContext(t.Context(), "POST", s.URL+"/mcp", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+agent+"-test")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", "2026-07-28")
		req.Header.Set("Mcp-Method", method)
		resp, err := s.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer checkClose(t, resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("cancel %s %s: HTTP %d, want %d", agent, params, resp.StatusCode, want)
		}
	}
	notify("sdk", `{"requestId":1}`, "notifications/initialized", 400)
	notify("sdk", `{"requestId":"1"}`, "notifications/cancelled", 202)
	notify("sdk", `{"requestId":1.5}`, "notifications/cancelled", 202)
	notify("sdk", `{"requestId":1,"reason":42}`, "notifications/cancelled", 202)
	notify("http", `{"requestId":1,"reason":"done"}`, "notifications/cancelled", 202)
	first.release()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if a, b := counts["http"].Load(), counts["sdk"].Load(); a != 1 || b != 2 {
		t.Fatalf("paid calls: cancelled agent=%d, other agent=%d", a, b)
	}
}

func TestPartialDeadline(t *testing.T) {
	var sent, active atomic.Int32
	handler := testHandler(t, func(r *http.Request) (*http.Response, error) {
		active.Add(1)
		defer active.Add(-1)
		if sent.Add(1) == 3 { // Tree and first top request have completed.
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return normal(r)
	}, false)
	deadline := make(chan time.Time, 1)
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		end := time.Now().Add(1500 * time.Millisecond)
		deadline <- end
		ctx, cancel := context.WithDeadline(r.Context(), end)
		defer cancel()
		handler.ServeHTTP(w, r.WithContext(ctx))
	}))
	defer s.Close()
	out := rawCall(t, s, "topic_candidates", object{
		"market": "RU", "seeds": []string{"чай", "кофе", "вода"}, "max_depth": 1,
		"rankings": []string{"popular"}, "max_paid_calls": 5,
	})
	if !time.Now().Before(<-deadline) || out["status"] != "partial" {
		t.Fatalf("expected partial response before HTTP deadline: %v", out)
	}
	rows := out["candidates"].([]any)
	usage := out["usage"].(object)
	if !slices.Contains(out["stop_reasons"].([]any), any("deadline")) || len(rows) != 1 || rows[0].(object)["phrase"] != "чай" ||
		usage["top"] != float64(2) || usage["estimated_kopecks"] != float64(4) || usage["uncertain"] != true || active.Load() != 0 {
		t.Fatalf("%v calls=%d active=%d", out, sent.Load(), active.Load())
	}
	// Advance the shared dispatcher past another full call before checking for late sends.
	next := fixture(t, normal).TopicCandidates(t.Context(), budget.New(nil, 1), topics("вода"))
	if next.Status != model.OK || sent.Load() != 3 || active.Load() != 0 {
		t.Fatalf("next=%v, prior calls=%d active=%d", next.Status, sent.Load(), active.Load())
	}
}

func TestDuplicateAndBudget(t *testing.T) {
	var sent atomic.Int32
	f := fixture(t, func(r *http.Request) (*http.Response, error) { sent.Add(1); return normal(r) })
	out := f.TopicCandidates(t.Context(), budget.New(new(int64(2)), 3), topics("чай", " ЧАЙ ", "кофе"))
	if out.Status != model.Partial || !slices.Contains(out.StopReasons, "budget_exhausted") || out.Usage.Top != 1 || sent.Load() != 2 || len(out.Candidates) != 1 || out.Candidates[0].Phrase != "чай" {
		t.Fatal(out, out.TopicsData)
	}
	in := topics("чай")
	in.Market = "RS"
	out = f.TopicCandidates(t.Context(), budget.New(nil, 1), in)
	if out.Status != model.Error || out.Issues[0].Code != model.UnsupportedMarket || sent.Load() != 2 {
		t.Fatal(out)
	}
}

func TestDialFailurePreservesNextPhraseBudget(t *testing.T) {
	tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.DNSError{IsNotFound: true, Err: "no such host"}
	}}
	top := 0
	f := fixture(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v2/wordstat/topRequests" {
			top++
			if top == 1 {
				return tr.RoundTrip(r)
			}
		}
		return normal(r)
	})
	out := f.KeywordMetrics(t.Context(), budget.New(new(int64(2)), 1), service.MetricsInput{
		Market: "RU", Phrases: []string{"чай", "кофе"}, Window: "rolling_30d",
	})
	if out.Status != model.Partial || len(out.Rows) != 2 || len(out.Issues) != 1 ||
		out.Rows[0].Reason == nil || *out.Rows[0].Reason != model.ProviderUnavailable ||
		out.Rows[1].Count30D == nil || *out.Rows[1].Count30D != 7 {
		t.Fatalf("metrics after failed dial: %+v, rows: %+v", out.Result, out.MetricsData)
	}
	u := out.Usage
	if top != 2 || u.Tree != 1 || u.Top != 1 || u.PaidCalls != 1 || u.EstimatedKopecks != 2 || *u.RemainingKopecks != 0 || u.Uncertain {
		t.Fatalf("attempts=%d usage=%+v", top, u)
	}
}

func TestNetworkFailures(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   model.Code
		cost   int64
	}{
		{429, model.RateLimited, 2}, {500, model.ProviderUnavailable, 0}, {503, model.ProviderUnavailable, 2}, {302, model.ProviderUnavailable, 2}, {0, model.ProviderUnavailable, 2},
	} {
		var sent atomic.Int32
		f := fixture(t, func(r *http.Request) (*http.Response, error) {
			if sent.Add(1) == 1 {
				return normal(r)
			}
			if tc.status == 0 {
				return nil, http.ErrServerClosed
			}
			resp := response("")
			resp.StatusCode = tc.status
			resp.Header.Set("Location", "https://example.invalid/")
			return resp, nil
		})
		out := f.TopicCandidates(t.Context(), budget.New(nil, 4), topics("чай", "ЧАЙ"))
		if out.Status != model.Error || out.Issues[0].Code != tc.code || sent.Load() != 2 || out.Usage.Top != 1 || out.Usage.EstimatedKopecks != tc.cost || out.Usage.Uncertain != (tc.cost != 0) {
			t.Fatal(tc, out, sent.Load())
		}
	}
}

func TestHistory(t *testing.T) {
	for _, date := range []string{"2026-11-01", "2026-12-01"} {
		f := fixture(t, func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/v2/wordstat/dynamics" {
				return response(`{"results":[{"date":"` + date + `T00:00:00Z","count":"0"}]}`), nil
			}
			return normal(r)
		})
		out := f.KeywordMetrics(t.Context(), budget.New(nil, 1), service.MetricsInput{Market: "RU", Phrases: []string{"чай"}, Window: "history", Period: "month", From: "2026-10-01", To: "2026-11-30"})
		if date == "2026-12-01" {
			if out.Issues[0].Code != model.InvalidProviderData {
				t.Fatal(out)
			}
			continue
		}
		if out.Status != model.Partial || out.Issues[0].Code != model.MissingPeriod || out.Rows[0].Points[0].Count != nil || *out.Rows[0].Points[1].Count != 0 {
			t.Fatal(out)
		}
	}
}

func TestFeedFaults(t *testing.T) {
	for _, body := range []string{feed(""), "<rss>"} {
		f := fixture(t, func(*http.Request) (*http.Response, error) { return response(body), nil })
		out := f.SearchCapabilities(t.Context(), budget.New(nil, 1), service.CapabilitiesInput{Market: "RU", Sources: []model.Source{model.GoogleTrendsRSS}})
		if body == "<rss>" {
			if out.Status != model.Partial || out.Issues[0].Code != model.InvalidProviderData {
				t.Fatal(out)
			}
		} else if out.Status != model.OK || *out.Capabilities[0].DataConfirmed {
			t.Fatal(out)
		}
	}
}
