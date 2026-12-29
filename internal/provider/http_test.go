package provider

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func reply(status int) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("ok"))}
}

func TestDestinations(t *testing.T) {
	c := NewClient("demo")
	if c.wordstat.Transport == c.rss.Transport || c.limits != NewClient("other").limits {
		t.Fatal("need separate transports and shared limits")
	}
	l := budget.New(nil, 3)
	for method, path := range map[budget.Method]string{budget.Tree: "getRegionsTree", budget.Top: "topRequests", budget.Dynamics: "dynamics", budget.Distribution: "regions"} {
		c.wordstat.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			p, _ := io.ReadAll(r.Body)
			if r.URL.String() != "https://searchapi.api.cloud.yandex.net/v2/wordstat/"+path || r.Method != "POST" || string(p) != "{}" || r.GetBody != nil || r.Header.Get("Authorization") != "Api-Key demo" || r.Header.Get("Content-Type") != "application/json" {
				t.Error("unexpected POST")
			}
			return reply(200), nil
		})
		if b, e := c.Wordstat(t.Context(), l, method, []byte("{}")); e != nil || string(b) != "ok" {
			t.Fatal(e)
		}
	}
	c.rss.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.String() != "https://trends.google.com/trending/rss?geo=RS" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected GET")
		}
		return reply(200), nil
	})
	if b, e := c.RSS(t.Context(), l, "RS"); e != nil || string(b) != "ok" {
		t.Fatal(e)
	}
	if u := l.Usage(); u.PaidCalls != 3 || u.EstimatedKopecks != 9 || u.RSS != 1 || u.Tree != 1 || u.Uncertain {
		t.Fatal(u)
	}
}

func TestSharedLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newLimits()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		starts := make(chan time.Time, 10)
		reads := make(chan bool, 10)
		l := budget.New(new(int64(20)), 10)
		for i := range 6 {
			c := NewClient("demo")
			c.limits = g
			c.wordstat.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
				starts <- time.Now()
				<-r.Context().Done()
				return nil, r.Context().Err()
			})
			c.rss.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
				reads <- true
				<-r.Context().Done()
				return nil, r.Context().Err()
			})
			m := budget.Top
			if i == 0 {
				m = budget.Tree
			}
			go c.Wordstat(ctx, l, m, []byte("{}"))
			go c.RSS(ctx, l, "RU")
			if i == 0 {
				synctest.Wait()
			}
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if len(starts) != 4 || len(reads) != 2 {
			t.Fatalf("active %d %d", len(starts), len(reads))
		}
		prev := <-starts
		for range 3 {
			now := <-starts
			if now.Sub(prev) < 100*time.Millisecond {
				t.Error("starts too close")
			}
			prev = now
		}
		cancel()
		synctest.Wait()
		if u := l.Usage(); len(starts) != 0 || u.Tree != 1 || u.Top != 3 || u.RSS != 2 || *u.RemainingKopecks != 14 || !u.Uncertain {
			t.Fatal(u)
		}
	})

}

func TestSingleAttempt(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   model.Code
		free   bool
	}{
		{429, model.RateLimited, false}, {307, model.ProviderUnavailable, false}, {401, model.ProviderDenied, true}, {403, model.ProviderDenied, true}, {500, model.ProviderUnavailable, true}, {503, model.ProviderUnavailable, false}, {0, model.ProviderTimeout, false},
	} {
		synctest.Test(t, func(t *testing.T) {
			c := NewClient("demo")
			c.limits = newLimits()
			calls := 0
			c.wordstat.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if tc.status == 0 {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				resp := reply(tc.status)
				resp.Header.Set("Location", "https://example.invalid/")
				return resp, nil
			})
			l := budget.New(nil, 1)
			start := time.Now()
			b, e := c.Wordstat(t.Context(), l, budget.Top, []byte("{}"))
			if tc.status == 0 && time.Since(start) != 8*time.Second {
				t.Error("wrong timeout")
			}
			if calls != 1 || b != nil || e == nil || e.Code != tc.code || e.Status != tc.status {
				t.Fatalf("status %d calls %d failure %v", tc.status, calls, e)
			}
			if u := l.Usage(); u.PaidCalls != 1 || u.Uncertain == tc.free || (u.EstimatedKopecks == 0) != tc.free {
				t.Fatal(u)
			}
		})
	}
}

func TestDecodedLimit(t *testing.T) {
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	z.Write(make([]byte, 8<<20+1))
	z.Close()
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(compressed.Bytes())
	}))
	defer s.Close()
	c := NewClient("")
	tr := s.Client().Transport
	c.rss.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Host = strings.TrimPrefix(s.URL, "https://")
		return tr.RoundTrip(r)
	})
	if b, e := c.RSS(t.Context(), budget.New(nil, 0), "RS"); b != nil || e == nil || e.Code != model.ResponseLimit {
		t.Fatal(len(b), e)
	}
}

func TestCanceledPacingRefundsBeforeDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewClient("demo")
		c.limits = newLimits()
		calls := 0
		c.wordstat.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
			calls++
			return reply(200), nil
		})
		l := budget.New(new(int64(2)), 1)
		if _, e := c.Wordstat(t.Context(), l, budget.Tree, []byte("{}")); e != nil {
			t.Fatal(e)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		if _, e := c.Wordstat(ctx, l, budget.Top, []byte("{}")); e == nil || e.Code != model.Deadline {
			t.Fatal(e)
		}
		if u := l.Usage(); calls != 1 || u.PaidCalls != 0 || *u.RemainingKopecks != 2 || u.Uncertain {
			t.Fatal(calls, u)
		}
		if _, e := c.Wordstat(t.Context(), l, budget.Top, []byte("{}")); e != nil {
			t.Fatal(e)
		}
		if _, e := c.Wordstat(t.Context(), l, budget.Top, []byte("{}")); e == nil || e.Code != model.CallLimit || calls != 2 {
			t.Fatal(calls, e)
		}
	})
}
