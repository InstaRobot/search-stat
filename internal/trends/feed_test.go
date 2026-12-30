package trends

import (
	"context"
	"os"
	"testing"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

type stubRSS struct {
	markets []string
	data    []byte
	failure *provider.Failure
}

func (s *stubRSS) RSS(_ context.Context, l *budget.Ledger, market string) ([]byte, *provider.Failure) {
	s.markets = append(s.markets, market)
	r, _ := l.Reserve(budget.RSS)
	r.Send()
	r.Settle(budget.Free)
	return s.data, s.failure
}

func TestSerbianFeed(t *testing.T) {
	data, err := os.ReadFile("testdata/rs.xml")
	if err != nil {
		t.Fatal(err)
	}
	client := &stubRSS{data: data}
	l := budget.New(nil, 0)
	cfg := config.GoogleTrendsRSS{Source: config.Source{Enabled: true}, Markets: map[string]bool{"RS": true}}
	call := NewCall(t.Context(), client, l, cfg, "RS")
	for range 2 {
		items, f := call.Feed()
		if f != nil || len(items) != 2 {
			t.Fatal(items, f)
		}
		a, b := items[0], items[1]
		if a.Title != "Мобилна веза" || a.ApproxTraffic == nil || *a.ApproxTraffic != "100+" || a.PublishedAt == nil || *a.PublishedAt != "2026-12-28T23:15:00Z" {
			t.Fatal(a)
		}
		if b.Title != "Niš & Beograd" || b.PublishedAt != nil || b.ApproxTraffic != nil {
			t.Fatal(b)
		}
	}
	if u := l.Usage(); len(client.markets) != 1 || client.markets[0] != "RS" || u.RSS != 1 || u.PaidCalls != 0 || u.Tree != 0 {
		t.Fatal(client.markets, u)
	}
}

func TestFeedFailures(t *testing.T) {
	denied := &provider.Failure{Code: model.ProviderDenied, Status: 403}
	client := &stubRSS{failure: denied}
	cfg := config.GoogleTrendsRSS{Markets: map[string]bool{"RU": true}}
	read := func(m string) *provider.Failure {
		_, f := NewCall(t.Context(), client, budget.New(nil, 0), cfg, m).Feed()
		return f
	}
	if f := read("RU"); f == nil || f.Code != model.NotConfigured {
		t.Fatal(f)
	}
	cfg.Enabled = true
	if f := read("RS"); f == nil || f.Code != model.UnsupportedMarket || len(client.markets) != 0 {
		t.Fatal(f)
	}
	if f := read("RU"); f != denied {
		t.Fatal(f)
	}
}

func TestParseFeed(t *testing.T) {
	empty, f := parseFeed([]byte("<rss><channel/></rss>"), "RS")
	if f != nil || empty == nil || len(empty) != 0 {
		t.Fatal(empty, f)
	}
	data := `<rss xmlns:g="https://trends.google.com/trending/rss" xmlns:x="urn:other"><channel><item><title>A</title><pubDate>Tue, 29 Dec 2026 16:00:00 GMT</pubDate><g:approx_traffic>2K+</g:approx_traffic><x:approx_traffic>wrong</x:approx_traffic></item></channel></rss>`
	items, f := parseFeed([]byte(data), "RS")
	if f != nil || len(items) != 1 || items[0].ApproxTraffic == nil || *items[0].ApproxTraffic != "2K+" || items[0].PublishedAt == nil || *items[0].PublishedAt != "2026-12-29T16:00:00Z" {
		t.Fatal(items, f)
	}
}

func TestOptionalTrafficAndZones(t *testing.T) {
	for zone, want := range map[string]string{"UTC": "16", "PST": "00", "PDT": "23", "-0700": "23"} {
		xml := `<rss xmlns:g="https://trends.google.com/trending/rss"><channel><item><title>A</title><pubDate>Tue, 29 Dec 2026 16:00:00 ` + zone + `</pubDate><g:approx_traffic/></item></channel></rss>`
		items, fail := parseFeed([]byte(xml), "RU")
		if fail != nil || len(items) != 1 || items[0].ApproxTraffic != nil || items[0].PublishedAt == nil || (*items[0].PublishedAt)[11:13] != want {
			t.Errorf("%s: %v %v", zone, items, fail)
		}
	}
}

func TestInvalidFeed(t *testing.T) {
	for _, data := range []string{
		"<rss><channel>", "<rss/>", "<html><channel/></html>", "<rss><channel/><channel/></rss>",
		"<rss><channel/></rss><extra/>", "junk<rss><channel/></rss>",
		"<rss><channel><link>https://example.invalid/?geo=RU</link></channel></rss>",
		"<rss><channel><link>?geo=RS&amp;geo=RU</link></channel></rss>",
		"<rss><channel><item/></channel></rss>",
		"<rss><channel><item><title>  </title></item></channel></rss>",
		"<rss><channel><item><title>A</title><pubDate>Tue, 29 Dec 2026 16:00:00 XXX</pubDate></item></channel></rss>",
		"<rss><channel><item><title>A</title><pubDate>bad</pubDate></item></channel></rss>",
	} {
		if items, f := parseFeed([]byte(data), "RS"); items != nil || f == nil || f.Code != model.InvalidProviderData {
			t.Errorf("%s: %v %v", data, items, f)
		}
	}
}
