// Package provider dispatches budgeted requests to fixed upstream endpoints.
package provider

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/ops"
)

const maxBody = 8 << 20

type limits struct {
	wordstat, rss chan struct{}
	pace          chan struct{}
	next          time.Time // guarded by pace, including while waiting for the next start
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
	return &Client{wordstat: newHTTP(), rss: newHTTP(), limits: processLimits, key: key}
}

// NewClientWithTransport replaces only HTTP I/O, retaining process-wide limits.
func NewClientWithTransport(key string, transport http.RoundTripper) *Client {
	c := NewClient(key)
	c.wordstat.Transport, c.rss.Transport = transport, transport
	return c
}

func newHTTP() *http.Client {
	return &http.Client{
		Transport:     &http.Transport{IdleConnTimeout: 90 * time.Second},
		Timeout:       8 * time.Second,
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

func (g *limits) start(ctx context.Context, r *budget.Reservation) bool {
	select {
	case g.pace <- struct{}{}:
		defer func() { <-g.pace }()
	case <-ctx.Done():
		return false
	}
	if wait := time.Until(g.next); wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return false
		}
	}
	if ctx.Err() != nil || !r.Send() {
		return false
	}
	g.next = time.Now().Add(100 * time.Millisecond)
	return true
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
	var sent bool
	if m == budget.RSS {
		sent = ctx.Err() == nil && r.Send()
	} else {
		sent = c.limits.start(ctx, r)
	}
	ops.Queue(ctx, time.Since(queued))
	if !sent {
		r.Release()
		return nil, &Failure{Code: model.Deadline}
	}
	resp, err := client.Do(req)
	if err != nil {
		r.Settle(budget.Uncertain)
		return nil, transportFailure(ctx, err)
	}
	defer resp.Body.Close()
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
		case 408, 504:
			code = model.ProviderTimeout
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
	if errors.Is(err, context.DeadlineExceeded) {
		return &Failure{Code: model.ProviderTimeout}
	}
	return &Failure{Code: model.ProviderUnavailable}
}
