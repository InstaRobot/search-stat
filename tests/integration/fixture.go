package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/provider"
	"github.com/InstaRobot/search-stat/internal/service"
)

type transport func(*http.Request) (*http.Response, error)

func (fn transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer func() { _ = r.Body.Close() }()
	}
	return fn(r)
}

func fixture(t *testing.T, fn transport) service.TopicsService {
	t.Helper()
	c := provider.NewClientWithTransport("fake", fn)
	enabled := config.Source{Enabled: true}
	return service.TopicsService{
		MetricsService: service.MetricsService{Client: c, Config: config.Wordstat{Source: enabled, Markets: map[string]config.Region{"RU": {ID: "123", Label: "Россия"}}},
			Now: func() time.Time { return time.Date(2026, 12, 29, 17, 0, 0, 0, time.UTC) }},
		RSS: c, FeedConfig: config.GoogleTrendsRSS{Source: enabled, Markets: map[string]bool{"RU": true}},
	}
}

func topics(seeds ...string) service.TopicsInput {
	return service.TopicsInput{Market: "RU", Seeds: seeds, MaxDepth: 1, Rankings: []string{"popular"}}
}

func response(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func feed(items string) string {
	return `<rss version="2.0"><channel><link>https://trends.google.com/trending/rss?geo=RU</link>` + items + `</channel></rss>`
}

func normal(r *http.Request) (*http.Response, error) {
	switch r.URL.Path {
	case "/trending/rss":
		return response(feed(`<item><title>чай один</title></item><item><title>ЧАЙ один</title></item><item><title>кофе один</title></item><item><title>кофе два</title></item>`)), nil
	case "/v2/wordstat/getRegionsTree":
		return response(`{"regions":[{"id":"123","label":"Россия"}]}`), nil
	case "/v2/wordstat/topRequests":
		var q struct{ Phrase string }
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			return nil, err
		}
		return response(fmt.Sprintf(`{"totalCount":"7","results":[{"phrase":%q,"count":"7"}],"associations":[]}`, q.Phrase)), nil
	default:
		return nil, fmt.Errorf("unexpected request %s", r.URL.Path)
	}
}

type barrier struct {
	arrived chan struct{}
	open    chan struct{}
	release func()
}

func newBarrier(n int) *barrier {
	open := make(chan struct{})
	return &barrier{make(chan struct{}, n), open, sync.OnceFunc(func() { close(open) })}
}
func (b *barrier) hold(ctx context.Context) {
	select {
	case b.arrived <- struct{}{}:
	case <-b.open:
		return
	case <-ctx.Done():
		return
	}
	select {
	case <-b.open:
	case <-ctx.Done():
	}
}
func (b *barrier) wait(t *testing.T) {
	t.Helper()
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	for range cap(b.arrived) {
		select {
		case <-b.arrived:
		case <-timer.C:
			t.Fatal("provider barrier timed out")
		}
	}
}
