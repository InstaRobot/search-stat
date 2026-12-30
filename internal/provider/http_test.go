package provider

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

func checkClose(t *testing.T, c io.Closer) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Error(err)
	}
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
			if now.Sub(prev) < 120*time.Millisecond {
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

func TestWordstatPacesWritesAfterConnectionSetup(t *testing.T) {
	checkWordstatPacing(t, 150*time.Millisecond, 60*time.Millisecond, 0)
}

func TestWordstatPacesDelayedWrite(t *testing.T) {
	checkWordstatPacing(t, 0, 0, 90*time.Millisecond)
}

type delayedWriteConn struct {
	net.Conn
	delay time.Duration
}

func (c *delayedWriteConn) Write(p []byte) (int, error) {
	time.Sleep(c.delay)
	c.delay = 0
	return c.Conn.Write(p)
}

func checkWordstatPacing(t *testing.T, firstDial, secondDial, firstWrite time.Duration) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		g := newLimits()
		start := time.Now()
		writes := make(chan time.Time, 2)
		done := make(chan *Failure, 2)
		respond := make(chan struct{})
		for i, delay := range []time.Duration{firstDial, secondDial} {
			c := NewClient("demo")
			c.limits = g
			// Vary connection setup and the first write independently.
			c.wordstat.Transport.(*http.Transport).DialTLSContext = func(context.Context, string, string) (net.Conn, error) {
				time.Sleep(delay)
				conn, peer := net.Pipe()
				go func() {
					defer checkClose(t, peer)
					req, err := http.ReadRequest(bufio.NewReader(peer))
					if err != nil {
						t.Error(err)
						return
					}
					defer checkClose(t, req.Body)
					writes <- time.Now()
					if _, err := io.Copy(io.Discard, req.Body); err != nil {
						t.Error(err)
						return
					}
					<-respond
					if _, err := io.WriteString(peer, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"); err != nil {
						t.Error(err)
					}
				}()
				if i == 0 && firstWrite > 0 {
					return &delayedWriteConn{Conn: conn, delay: firstWrite}, nil
				}
				return conn, nil
			}
			go func() {
				_, fail := c.Wordstat(t.Context(), budget.New(nil, 1), budget.Top, []byte("{}"))
				done <- fail
			}()
			synctest.Wait()
		}
		// Both requests must be on the wire before either response arrives.
		time.Sleep(time.Second)
		synctest.Wait()
		close(respond)
		if len(writes) != 2 {
			t.Fatal("requests blocked waiting for a response")
		}
		first, second := <-writes, <-writes
		if secondDial < firstDial && first.Sub(start) > secondDial {
			t.Errorf("fast connection blocked by slow dial for %v", first.Sub(start)-secondDial)
		}
		if gap := second.Sub(first); gap < 120*time.Millisecond {
			t.Errorf("only %v between Wordstat writes", gap)
		}
		for range 2 {
			if fail := <-done; fail != nil {
				t.Fatal(fail)
			}
		}
	})
}

type interruptedBody struct{}

func (interruptedBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
func (interruptedBody) Close() error             { return nil }
func TestInterruptedResponseAfterSuccessHeaders(t *testing.T) {
	c := NewClientWithTransport("demo", roundTrip(func(*http.Request) (*http.Response, error) {
		resp := reply(200)
		resp.Body = interruptedBody{}
		return resp, nil
	}))
	l := budget.New(nil, 1)
	body, fail := c.Wordstat(t.Context(), l, budget.Top, []byte("{}"))
	if fail == nil || fail.Code != model.ProviderUnavailable || body != nil || l.Usage().EstimatedKopecks != 2 || l.Usage().PaidCalls != 1 {
		t.Fatal(fail, l.Usage())
	}
}

func TestSingleAttempt(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   model.Code
		free   bool
	}{
		{429, model.RateLimited, false}, {307, model.ProviderRejected, false}, {401, model.ProviderDenied, true}, {403, model.ProviderDenied, true}, {500, model.ProviderUnavailable, true}, {503, model.ProviderUnavailable, false}, {408, model.ProviderTimeout, false}, {504, model.ProviderTimeout, false}, {0, model.ProviderTimeout, false},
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

func TestFailureBeforeConnection(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  string
		code model.Code
	}{
		{"rejected header", "invalid\x00value", model.ProviderUnavailable},
		{"DNS timeout", "demo", model.ProviderTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient(tc.key)
			c.limits = newLimits()
			c.wordstat.Transport.(*http.Transport).DialContext = func(context.Context, string, string) (net.Conn, error) {
				return nil, &net.DNSError{IsTimeout: true, Err: "timeout"}
			}
			l := budget.New(new(int64(2)), 1)
			if _, fail := c.Wordstat(t.Context(), l, budget.Top, []byte("{}")); fail == nil || fail.Code != tc.code {
				t.Fatalf("failure=%v want=%s", fail, tc.code)
			}
			if u := l.Usage(); u.PaidCalls != 0 || u.Top != 0 || u.EstimatedKopecks != 0 || *u.RemainingKopecks != 2 || u.Uncertain {
				t.Fatalf("charged before connection: %+v", u)
			}
		})
	}
}

func TestStalledTLSHandshake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewClient("demo")
		c.limits = newLimits()
		conn, peer := net.Pipe()
		defer checkClose(t, peer)
		c.wordstat.Transport.(*http.Transport).DialContext = func(context.Context, string, string) (net.Conn, error) {
			return conn, nil
		}
		// Read the ClientHello but never send a ServerHello.
		closed := make(chan int64, 1)
		go func() {
			n, _ := io.Copy(io.Discard, peer)
			closed <- n
		}()
		l := budget.New(new(int64(2)), 1)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		done := make(chan *Failure, 1)
		go func() {
			_, fail := c.Wordstat(ctx, l, budget.Top, []byte("{}"))
			done <- fail
		}()
		synctest.Wait()
		// A slow TLS handshake must not block an independent agent.
		other := NewClient("other")
		other.limits = c.limits
		other.wordstat.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
			return reply(200), nil
		})
		funds := budget.New(new(int64(2)), 1)
		short, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer stop()
		if _, fail := other.Wordstat(short, funds, budget.Top, []byte("{}")); fail != nil {
			t.Fatal("independent call", fail)
		}
		if u := funds.Usage(); u.PaidCalls != 1 || *u.RemainingKopecks != 0 || u.Uncertain {
			t.Fatalf("independent call: %+v", u)
		}
		if fail := <-done; fail == nil || fail.Code != model.Deadline {
			t.Fatal(fail)
		}
		if _, fail := other.Wordstat(t.Context(), budget.New(nil, 1), budget.Top, []byte("{}")); fail != nil {
			t.Fatal("next call after handshake cancellation", fail)
		}
		time.Sleep(8 * time.Second)
		synctest.Wait()
		select {
		case n := <-closed:
			if n == 0 {
				t.Error("TLS handshake never started")
			}
		default:
			t.Error("TLS connection outlived the provider timeout")
		}
		if u := l.Usage(); u.PaidCalls != 0 || u.Top != 0 || u.EstimatedKopecks != 0 || *u.RemainingKopecks != 2 || u.Uncertain {
			t.Fatalf("charged during handshake: %+v", u)
		}
	})
}

func TestDisconnectAfterSendKeepsCharge(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	defer s.Close()
	c := NewClientWithTransport("demo", roundTrip(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Host = strings.TrimPrefix(s.URL, "https://")
		return s.Client().Transport.RoundTrip(r)
	}))
	l := budget.New(new(int64(2)), 1)
	if _, fail := c.Wordstat(t.Context(), l, budget.Top, []byte("{}")); fail == nil || fail.Code != model.ProviderUnavailable {
		t.Fatal(fail)
	}
	if u := l.Usage(); u.PaidCalls != 1 || u.Top != 1 || u.EstimatedKopecks != 2 || *u.RemainingKopecks != 0 || !u.Uncertain {
		t.Fatalf("unconfirmed charge lost: %+v", u)
	}
}

func TestRSSDisconnectDoesNotReplay(t *testing.T) {
	var reads atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reads.Add(1) == 2 {
			// Drop the connection after receiving the second call's GET.
			panic(http.ErrAbortHandler)
		}
		if _, err := io.WriteString(w, "feed"); err != nil {
			t.Error(err)
		}
	}))
	defer s.Close()
	c := NewClient("")
	tr := c.rss.Transport.(*http.Transport)
	tr.DialTLSContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", s.Listener.Addr().String())
	}
	defer tr.CloseIdleConnections()
	if _, fail := c.RSS(t.Context(), budget.New(nil, 0), "RS"); fail != nil {
		t.Fatal(fail)
	}
	l := budget.New(nil, 0)
	_, fail := c.RSS(t.Context(), l, "RS")
	if reads.Load() != 2 || l.Usage().RSS != 1 || fail == nil || fail.Code != model.ProviderUnavailable {
		t.Fatalf("second call: provider GETs=%d, usage.rss=%d, failure=%v", reads.Load()-1, l.Usage().RSS, fail)
	}
}

func TestDecodedLimit(t *testing.T) {
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	if _, err := z.Write(make([]byte, 8<<20+1)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		if _, err := w.Write(compressed.Bytes()); err != nil {
			t.Error(err)
		}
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

func TestCanceledWhileConnected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewClient("demo")
		c.limits = newLimits()
		c.limits.next = time.Now().Add(time.Second)
		connected := false
		read := make(chan int, 1)
		c.wordstat.Transport.(*http.Transport).DialTLSContext = func(context.Context, string, string) (net.Conn, error) {
			conn, peer := net.Pipe()
			connected = true
			go func() { defer checkClose(t, peer); n, _ := peer.Read(make([]byte, 1)); read <- n }()
			return conn, nil
		}
		l := budget.New(new(int64(2)), 1)
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		_, fail := c.Wordstat(ctx, l, budget.Top, []byte("{}"))
		if fail == nil || fail.Code != model.Deadline || !connected || <-read != 0 || l.Usage().PaidCalls != 0 || *l.Usage().RemainingKopecks != 2 {
			t.Fatal(fail, l.Usage())
		}
	})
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

// Yandex allows ten requests in any second. Network delay varies, so evenly
// spaced sends arrive slightly closer together.
func TestWordstatQuotaWithNetworkJitter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newLimits()
		var mu sync.Mutex
		var arrivals []time.Time
		var sent atomic.Int32
		quota := roundTrip(func(*http.Request) (*http.Response, error) {
			if sent.Add(1)%3 == 1 {
				time.Sleep(15 * time.Millisecond)
			}
			mu.Lock()
			now := time.Now()
			arrivals = slices.DeleteFunc(arrivals, func(at time.Time) bool { return now.Sub(at) >= time.Second })
			arrivals = append(arrivals, now)
			busy := len(arrivals) > 10
			mu.Unlock()
			time.Sleep(200 * time.Millisecond)
			if busy {
				return reply(429), nil
			}
			return reply(200), nil
		})
		var agents sync.WaitGroup
		for range 5 {
			agents.Go(func() {
				c := NewClient("demo")
				c.limits, c.wordstat.Transport = g, quota
				l := budget.New(nil, 20)
				for range 20 {
					if _, fail := c.Wordstat(t.Context(), l, budget.Dynamics, []byte("{}")); fail != nil {
						t.Errorf("send %d: %+v", sent.Load(), fail)
						return
					}
				}
			})
		}
		agents.Wait()
		if sent.Load() != 100 {
			t.Error("unfinished work after", sent.Load())
		}
	})
}

func TestRateLimitPausesWaitingRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewClient("demo")
		c.limits = newLimits()
		var mu sync.Mutex
		var starts []time.Time
		var rejected time.Time
		c.wordstat.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
			mu.Lock()
			starts = append(starts, time.Now())
			first := len(starts) == 1
			mu.Unlock()
			if !first {
				return reply(200), nil
			}
			time.Sleep(50 * time.Millisecond) // The second request is already waiting.
			rejected = time.Now()
			return reply(429), nil
		})
		var calls sync.WaitGroup
		for range 2 {
			calls.Go(func() {
				_, _ = c.Wordstat(t.Context(), budget.New(nil, 1), budget.Top, []byte("{}"))
			})
		}
		calls.Wait()
		if len(starts) != 2 || starts[1].Sub(rejected) < time.Second {
			t.Fatalf("no pause after a rejection: %v, %v", rejected, starts)
		}
	})
}
