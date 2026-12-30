// Package trends reads Google Trends RSS for a single tool invocation.
package trends

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

type Client interface {
	RSS(context.Context, *budget.Ledger, string) ([]byte, *provider.Failure)
}

type Item struct {
	Title         string  `json:"title"`
	PublishedAt   *string `json:"published_at"`
	ApproxTraffic *string `json:"approx_traffic"`
}

type Call struct {
	feed func() ([]Item, *provider.Failure)
}

func NewCall(ctx context.Context, client Client, ledger *budget.Ledger, cfg config.GoogleTrendsRSS, market string) *Call {
	return &Call{feed: sync.OnceValues(func() ([]Item, *provider.Failure) {
		if !cfg.Enabled {
			return nil, &provider.Failure{Code: model.NotConfigured}
		}
		if !cfg.Markets[market] {
			return nil, &provider.Failure{Code: model.UnsupportedMarket}
		}
		data, f := client.RSS(ctx, ledger, market)
		if f != nil {
			return nil, f
		}
		return parseFeed(data, market)
	})}
}

// Feed returns the shared, read-only items in source order.
func (c *Call) Feed() ([]Item, *provider.Failure) { return c.feed() }

type channel struct {
	Links []string `xml:"link"`
	Items []struct {
		Title   string  `xml:"title"`
		Date    *string `xml:"pubDate"`
		Traffic *string `xml:"https://trends.google.com/trending/rss approx_traffic"`
	} `xml:"item"`
}

// Decode exactly one RSS root, allowing comments and whitespace around it.
func readChannel(data []byte) *channel {
	d := xml.NewDecoder(bytes.NewReader(data))
	var ch *channel
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return ch
		}
		if err != nil {
			return nil
		}
		switch v := tok.(type) {
		case xml.CharData:
			if len(bytes.TrimSpace(v)) != 0 {
				return nil
			}
		case xml.StartElement:
			if ch != nil || v.Name != (xml.Name{Local: "rss"}) {
				return nil
			}
			var root struct {
				Channels []channel `xml:"channel"`
			}
			if d.DecodeElement(&root, &v) != nil || len(root.Channels) != 1 {
				return nil
			}
			ch = &root.Channels[0]
		}
	}
}

func matchesMarket(link, market string) bool {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	geo := q["geo"]
	return err == nil && (len(geo) == 0 || len(geo) == 1 && geo[0] == market)
}

func parseFeed(data []byte, market string) ([]Item, *provider.Failure) {
	invalid := &provider.Failure{Code: model.InvalidProviderData}
	ch := readChannel(data)
	if ch == nil {
		return nil, invalid
	}
	for _, link := range ch.Links {
		if !matchesMarket(link, market) {
			return nil, invalid
		}
	}
	items := make([]Item, len(ch.Items))
	for i, row := range ch.Items {
		if strings.TrimSpace(row.Title) == "" || utf8.RuneCountInString(row.Title) > 1024 {
			return nil, invalid
		}
		if row.Traffic != nil && strings.TrimSpace(*row.Traffic) == "" {
			row.Traffic = nil
		}
		if row.Traffic != nil && utf8.RuneCountInString(*row.Traffic) > 400 {
			return nil, invalid
		}
		items[i] = Item{Title: row.Title, ApproxTraffic: row.Traffic}
		if row.Date != nil {
			date := strings.TrimSpace(*row.Date)
			// Never let time.Parse silently interpret unknown abbreviations as UTC.
			if i := strings.LastIndexByte(date, ' '); i >= 0 {
				switch date[i+1:] {
				case "GMT", "UTC":
					date = date[:i] + " +0000"
				case "PST":
					date = date[:i] + " -0800"
				case "PDT":
					date = date[:i] + " -0700"
				}
			}
			t, err := time.Parse("Mon, 2 Jan 2006 15:04:05 -0700", date)
			if err != nil {
				return nil, invalid
			}
			utc := t.UTC().Format(time.RFC3339)
			items[i].PublishedAt = &utc
		}
	}
	return items, nil
}
