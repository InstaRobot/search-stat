// Package provider dispatches budgeted requests to fixed upstream endpoints.
package provider

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/ops"
)

const maxBody = 8 << 20

// Yandex allows ten Wordstat requests in any second. Leave a margin, since
// network delay can bring evenly spaced requests closer together.
const wordstatInterval = 120 * time.Millisecond

// rateLimitPause lets the provider's one-second window empty after a rejection.
const rateLimitPause = time.Second

type limits struct {
	wordstat, rss chan struct{}
	pace          chan struct{} // held from the wait for a start through the write
	mu            sync.Mutex
	next          time.Time // guarded by mu
}

// delay moves the next start forward, never back.
func (g *limits) delay(d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if next := time.Now().Add(d); next.After(g.next) {
		g.next = next
	}
}

func (g *limits) wait() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return time.Until(g.next)
}

func newLimits() *limits {
	return &limits{wordstat: make(chan struct{}, 4), rss: make(chan struct{}, 2), pace: make(chan struct{}, 1)}
}

var processLimits = newLimits()

type Client struct {
	wordstat, rss *http.Client
	limits        *limits
	key           string
}

func NewClient(key string) *Client {
	return &Client{
		wordstat: newHTTP(cap(processLimits.wordstat), false),
		rss:      newHTTP(cap(processLimits.rss), true),
		limits:   processLimits,
		key:      key,
	}
}

// NewClientWithTransport replaces only HTTP I/O, retaining process-wide limits.
func NewClientWithTransport(key string, transport http.RoundTripper) *Client {
	c := NewClient(key)
	c.wordstat.Transport, c.rss.Transport = transport, transport
	return c
}

func newHTTP(maxConns int, disableKeepAlives bool) *http.Client {
	const timeout = 8 * time.Second
	// The request holding a connection owns it exclusively while waiting
	// for the write interval. A cancellation can safely close that connection.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	return &http.Client{
		// net/http can continue dialing after the caller has stopped waiting.
		Transport: &http.Transport{
			Protocols:           protocols,
			DialContext:         (&net.Dialer{Timeout: timeout}).DialContext,
			TLSHandshakeTimeout: timeout,
			MaxConnsPerHost:     maxConns,
			MaxIdleConnsPerHost: maxConns,
			IdleConnTimeout:     90 * time.Second,
			// A reused connection lets net/http replay an RSS GET on EOF
			// after the provider received it, bypassing the per-call ledger.
			DisableKeepAlives: disableKeepAlives,
		},
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Failure retains the upstream status without exposing request or response data.
type Failure struct {
	Code   model.Code
	Status int
}

var paths = map[budget.Method]string{
	budget.Top: "topRequests", budget.Dynamics: "dynamics", budget.Distribution: "regions", budget.Tree: "getRegionsTree",
}

func (c *Client) Wordstat(ctx context.Context, l *budget.Ledger, m budget.Method, p []byte) ([]byte, *Failure) {
	path, ok := paths[m]
	if !ok || len(p) == 0 {
		return nil, &Failure{Code: model.InvalidArgument}
	}
	if c.key == "" {
		return nil, &Failure{Code: model.NotConfigured}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://searchapi.api.cloud.yandex.net/v2/wordstat/"+path, bytes.NewReader(p))
	if err != nil {
		return nil, &Failure{Code: model.InternalError}
	}
	req.GetBody = nil // A paid POST must never be replayed.
	// Present a streaming body while retaining ContentLength. Go's HTTP/1
	// transport flushes headers before reading a stream. With a bare
	// bytes.Reader, WroteRequest can run before the first connection write.
	req.Body = struct{ io.ReadCloser }{req.Body}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Api-Key "+c.key)
	return c.dispatch(req, l, m, c.wordstat, c.limits.wordstat)
}

func (c *Client) RSS(ctx context.Context, l *budget.Ledger, geo string) ([]byte, *Failure) {
	if len(geo) != 2 || geo[0] < 'A' || geo[0] > 'Z' || geo[1] < 'A' || geo[1] > 'Z' {
		return nil, &Failure{Code: model.InvalidArgument}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://trends.google.com/trending/rss?geo="+geo, nil)
	if err != nil {
		return nil, &Failure{Code: model.InternalError}
	}
	return c.dispatch(req, l, budget.RSS, c.rss, c.limits.rss)
}

// acquireStart reserves the next Wordstat start. Its caller must signal
// started once the write has been attempted, including on transport failure.
func (g *limits) acquireStart(ctx context.Context) bool {
	select {
	case g.pace <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	// Another request can be rejected during the wait and extend it.
	for wait := g.wait(); wait > 0 && ctx.Err() == nil; wait = g.wait() {
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
	}
	if ctx.Err() != nil {
		<-g.pace
		return false
	}
	return true
}

func (g *limits) started() {
	g.delay(wordstatInterval)
	<-g.pace
}

func (c *Client) dispatch(req *http.Request, l *budget.Ledger, m budget.Method, client *http.Client, slots chan struct{}) ([]byte, *Failure) {
	r, code := l.Reserve(m)
	if code != "" {
		return nil, &Failure{Code: code}
	}
	ctx := req.Context()
	queued := time.Now()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		ops.Queue(ctx, time.Since(queued))
		r.Release()
		return nil, &Failure{Code: model.Deadline}
	}
	_, standard := client.Transport.(*http.Transport)
	ready := ctx.Err() == nil && (standard || m == budget.RSS || c.limits.acquireStart(ctx))
	ops.Queue(ctx, time.Since(queued))
	if !ready {
		r.Release()
		return nil, &Failure{Code: model.Deadline}
	}
	// Hold the reservation during DNS, TCP and TLS. Once a connection is
	// available a failed write can no longer be assumed non-billable.
	var traced atomic.Bool
	trace := &httptrace.ClientTrace{
		GetConn: func(string) { traced.Store(true) },
		GotConn: func(httptrace.GotConnInfo) { r.Send() },
	}
	if m != budget.RSS && standard {
		// Dial in parallel. Serialize only from connection readiness through
		// the write, without waiting for the provider's response.
		waitCtx, cancel := context.WithTimeout(ctx, client.Timeout)
		defer cancel()
		var held atomic.Bool
		release := func() {
			if held.Swap(false) {
				c.limits.started()
			}
		}
		trace.GotConn = func(info httptrace.GotConnInfo) {
			start := time.Now()
			ok := c.limits.acquireStart(waitCtx)
			ops.Queue(ctx, time.Since(start))
			if !ok {
				// GotConn cannot return an error. Prevent net/http from sending
				// headers after cancellation, before releasing the reservation.
				_ = info.Conn.Close()
				return
			}
			held.Store(true)
			r.Send()
		}
		trace.WroteRequest = func(httptrace.WroteRequestInfo) { release() }
		defer release()
	} else if m != budget.RSS {
		// Injected transports may have no trace hooks. Pace RoundTrip calls.
		c.limits.started()
	}
	// A panic during transport must not leak a reservation or report a
	// potentially sent request as free. Settlement is idempotent.
	defer func() {
		if v := recover(); v != nil {
			if !standard && !traced.Load() {
				r.Send()
			}
			if !r.Release() {
				r.Settle(budget.Uncertain)
			}
			panic(v)
		}
	}()
	resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if !standard && !traced.Load() {
		// A custom RoundTripper without trace hooks cannot prove non-delivery.
		r.Send()
	}
	if err != nil {
		if !r.Release() {
			r.Settle(budget.Uncertain)
		}
		return nil, transportFailure(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }() // Closing cannot change the charge.
	status := resp.StatusCode
	if status < 200 || status >= 300 {
		outcome := budget.Uncertain
		code := model.ProviderUnavailable
		switch status {
		case 401, 403:
			code, outcome = model.ProviderDenied, budget.Free
		case 500:
			outcome = budget.Free
		case 429:
			code = model.RateLimited
			if m != budget.RSS {
				c.limits.delay(rateLimitPause)
			}
		case 408, 504:
			code = model.ProviderTimeout
		default:
			if status >= 300 && status < 500 {
				code = model.ProviderRejected
			}
		}
		r.Settle(outcome)
		return nil, &Failure{Code: code, Status: status}
	}
	r.Settle(budget.Charged)
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, transportFailure(ctx, err)
	}
	if len(body) > maxBody {
		return nil, &Failure{Code: model.ResponseLimit}
	}
	return body, nil
}

func transportFailure(ctx context.Context, err error) *Failure {
	if ctx.Err() != nil {
		return &Failure{Code: model.Deadline}
	}
	if e, ok := errors.AsType[net.Error](err); errors.Is(err, context.DeadlineExceeded) || (ok && e.Timeout()) {
		return &Failure{Code: model.ProviderTimeout}
	}
	return &Failure{Code: model.ProviderUnavailable}
}
