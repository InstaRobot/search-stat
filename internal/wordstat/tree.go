// Package wordstat adapts Wordstat requests for one tool call.
package wordstat

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/provider"
)

type Client interface {
	Wordstat(context.Context, *budget.Ledger, budget.Method, []byte) ([]byte, *provider.Failure)
}

type Market struct {
	id     string
	labels map[string]string
}

// Descendant excludes the country itself and regions outside its subtree.
func (m *Market) Descendant(id string) (string, bool) {
	label, ok := m.labels[id]
	return label, ok
}

// Count only fresh operations. Cache hits must neither increase nor reset
// the streak. The service performs batches sequentially.
func (c *Call) observe(f *provider.Failure) {
	if f == nil {
		c.failures.Store(0)
		return
	}
	switch f.Code {
	case model.ProviderTimeout, model.ProviderUnavailable, model.InvalidProviderData, model.ResponseLimit, model.RateLimited:
		c.failures.Add(1)
	}
}

func (c *Call) RepeatedFailures() bool { return c.failures.Load() >= 3 }

type Call struct {
	failures      atomic.Int32
	tops          sync.Map // model.RequestKey -> topLookup, scoped to this call
	dynamics      sync.Map // model.RequestKey -> dynamicsLookup
	distributions sync.Map // model.RequestKey -> distributionLookup
	send          func(budget.Method, []byte) ([]byte, *provider.Failure)
	resolve       func() (*Market, *provider.Failure)
	folder        string
}

// Preflight checks local configuration and the first paid operation before
// fetching a region tree or an optional RSS feed.
func Preflight(cfg config.Wordstat, market string, ledger *budget.Ledger, method budget.Method) model.Code {
	if !cfg.Enabled {
		return model.NotConfigured
	}
	if _, ok := cfg.Markets[market]; !ok {
		return model.UnsupportedMarket
	}
	return ledger.Check(method)
}

// NewCall shares one tree lookup, including failures, across a single tool invocation.
func NewCall(ctx context.Context, client Client, ledger *budget.Ledger, cfg config.Wordstat, market string) *Call {
	c := &Call{folder: cfg.FolderID, send: func(method budget.Method, p []byte) ([]byte, *provider.Failure) {
		return client.Wordstat(ctx, ledger, method, p)
	}}
	country, ok := cfg.Markets[market]
	c.resolve = sync.OnceValues(func() (*Market, *provider.Failure) {
		if !ok {
			return nil, &provider.Failure{Code: model.UnsupportedMarket}
		}
		data, fail := c.sendJSON(budget.Tree, map[string]any{})
		if fail != nil {
			return nil, fail
		}
		return parseTree(data, country)
	})
	return c
}

func (c *Call) Resolve() (*Market, *provider.Failure) { return c.resolve() }

type node struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Children []node `json:"children"`
}

func parseTree(data []byte, country config.Region) (*Market, *provider.Failure) {
	var tree struct {
		Regions []node `json:"regions"`
	}
	invalid := &provider.Failure{Code: model.InvalidProviderData}
	if json.Unmarshal(data, &tree) != nil || tree.Regions == nil {
		return nil, invalid
	}
	seen := make(map[string]bool)
	var market *Market
	var visit func([]node, bool) bool
	visit = func(nodes []node, inside bool) bool {
		for _, n := range nodes {
			if seen[n.ID] || !validText(n.ID) || !validText(n.Label) {
				return false
			}
			seen[n.ID] = true
			match := n.ID == country.ID && n.Label == country.Label
			if match {
				market = &Market{id: n.ID, labels: make(map[string]string)}
			}
			if inside {
				market.labels[n.ID] = n.Label
			}
			if !visit(n.Children, inside || match) {
				return false
			}
		}
		return true
	}
	if !visit(tree.Regions, false) {
		return nil, invalid
	}
	if market == nil {
		return nil, &provider.Failure{Code: model.UnsupportedMarket}
	}
	return market, nil
}

// Request pins Top and Dynamics to the verified country. Distribution uses
// a different wire format and must be filtered locally by descendant ID.
func (c *Call) Request(method budget.Method, fields map[string]any) ([]byte, *provider.Failure) {
	if method != budget.Top && method != budget.Dynamics {
		return nil, &provider.Failure{Code: model.InvalidArgument}
	}
	market, fail := c.Resolve()
	if fail != nil {
		return nil, fail
	}
	req := make(map[string]any, len(fields)+2)
	for k, v := range fields {
		if !strings.EqualFold(k, "folderId") && !strings.EqualFold(k, "regions") {
			req[k] = v
		}
	}
	req["regions"] = []string{market.id}
	return c.sendJSON(method, req)
}

// Omit folderId to let Yandex use the service account's own folder.
func (c *Call) sendJSON(method budget.Method, req map[string]any) ([]byte, *provider.Failure) {
	if c.folder != "" {
		req["folderId"] = c.folder
	}
	data, err := json.Marshal(req)
	if err != nil {
		return nil, &provider.Failure{Code: model.InvalidArgument}
	}
	return c.send(method, data)
}
