// Package mcpserver exposes search tools over stateless Streamable HTTP.
package mcpserver

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/InstaRobot/search-stat/internal/access"
	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/buildinfo"
	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/model"
	"github.com/InstaRobot/search-stat/internal/ops"
	"github.com/InstaRobot/search-stat/internal/provider"
	"github.com/InstaRobot/search-stat/internal/service"
	"github.com/InstaRobot/search-stat/internal/trends"
	"github.com/InstaRobot/search-stat/internal/wordstat"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

//go:embed schemas.json
var schemas []byte

var serverInfo = &mcp.Implementation{Name: "search-stat", Version: buildinfo.Version}

func New(cfg *config.Config, s service.TopicsService) http.Handler {
	var contract struct{ Tools []*mcp.Tool }
	if err := json.Unmarshal(schemas, &contract); err != nil {
		panic(err)
	}
	tools := make(map[string]*mcp.Tool)
	for _, tool := range contract.Tools {
		tools[tool.Name] = tool
	}
	server := mcp.NewServer(serverInfo, &mcp.ServerOptions{Logger: slog.New(slog.DiscardHandler), SupportedProtocolVersions: []string{"2026-07-28", "2025-11-25"}})
	register(server, tools["search_capabilities"], s.SearchCapabilities)
	register(server, tools["keyword_ideas"], s.KeywordIdeas)
	register(server, tools["keyword_metrics"], s.KeywordMetrics)
	register(server, tools["topic_candidates"], s.TopicCandidates)
	a := adapter{s}
	register(server, tools["keyword_regions"], a.regions)
	register(server, tools["google_trending_now"], a.trending)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Logger: slog.New(slog.DiscardHandler), Stateless: true, JSONResponse: true})
	mux := http.NewServeMux()
	mux.Handle("POST /mcp", access.Middleware(cfg, boundedBody(handler)))
	return mux
}

func register[I any, O toolOutput](server *mcp.Server, tool *mcp.Tool, call func(context.Context, *budget.Ledger, I) O) {
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in I) (*mcp.CallToolResult, json.RawMessage, error) {
		// The SDK normalizes integer arguments before decoding the typed input.
		var ledger *budget.Ledger
		if limits, ok := any(in).(interface{ NewLedger() *budget.Ledger }); ok {
			ledger = limits.NewLedger()
		} else {
			ledger = budget.New(nil, 0)
		}
		// SDK sessions can detach cancellation while retaining context values.
		if request, ok := ctx.Value(requestKey{}).(context.Context); ok {
			var cancel context.CancelFunc
			reqContext := ctx
			ctx, cancel = context.WithCancel(request)
			defer cancel()
			stop := context.AfterFunc(reqContext, cancel)
			defer stop()
		}
		// Leave the transport time to serialize a partial result.
		if end, ok := ctx.Deadline(); ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, end.Add(-500*time.Millisecond))
			defer cancel()
		}
		data, status, err := encodeResult(call(ctx, ledger, in), maxResultBytes)
		if err != nil {
			return nil, nil, err
		}
		ops.Record(ctx, tool.Name, status, ledger.Usage())
		if status == model.Error {
			// The SDK skips automatic structured output for tool errors.
			return &mcp.CallToolResult{IsError: true, StructuredContent: data, Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil, nil
		}
		return nil, data, nil
	})
}

type adapter struct{ service.TopicsService }

type regionsInput struct {
	budget.Limits
	Market string `json:"market"`
	Device string `json:"device"`
	Phrase string `json:"phrase"`
	Match  string `json:"match"`
	Level  string `json:"level"`
	Limit  int    `json:"limit"`
}

type trendingInput struct {
	Market string `json:"market"`
	Limit  int    `json:"limit"`
}

type listResult[T any] struct {
	service.Result
	Source model.Source `json:"source"`
	Device string       `json:"device,omitempty"`
	Phrase string       `json:"phrase,omitempty"`
	Level  string       `json:"level,omitempty"`
	Items  []T          `json:"items"`
}

func (a adapter) regions(ctx context.Context, l *budget.Ledger, in regionsInput) listResult[wordstat.RegionRow] {
	var rows []wordstat.RegionRow
	var f *provider.Failure
	if !a.Config.Enabled {
		f = &provider.Failure{Code: model.NotConfigured}
	} else {
		call := wordstat.NewCall(ctx, a.Client, l, a.Config, in.Market)
		rows, f = call.GetRegionsDistribution(in.Phrase, in.Match, in.Device, in.Level, in.Limit)
	}
	out := list(a.Now, l, in.Market, model.Wordstat, rows, f)
	out.Device, out.Phrase, out.Level = in.Device, in.Phrase, in.Level
	return out
}

func (a adapter) trending(ctx context.Context, l *budget.Ledger, in trendingInput) listResult[trends.Item] {
	items, f := trends.NewCall(ctx, a.RSS, l, a.FeedConfig, in.Market).Feed()
	return list(a.Now, l, in.Market, model.GoogleTrendsRSS, items[:min(len(items), in.Limit)], f)
}

func list[T any](now func() time.Time, l *budget.Ledger, market string, source model.Source, items []T, f *provider.Failure) listResult[T] {
	if now == nil {
		now = time.Now
	}
	out := listResult[T]{Result: service.Result{Market: market, RetrievedAt: now().UTC().Format(time.RFC3339), Status: model.OK, Issues: []model.Issue{}, Usage: l.Usage()}, Source: source, Items: items}
	if f != nil {
		out.Status = model.Error
		out.Items = []T{}
		out.Issues = append(out.Issues, model.LookupIssue(source, f.Code))
	}
	out.Issues = out.Usage.AppendWarning(out.Issues)
	return out
}

type requestKey struct{}

func boundedBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || typ != "application/json" {
			http.Error(w, "unsupported media type", 415)
			return
		}
		const limit = 256 << 10
		body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if len(body) > limit {
			http.Error(w, "request too large", 413)
			return
		}
		if err != nil {
			http.Error(w, "bad request", 400)
			return
		}
		if !json.Valid(body) {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"Parse error"}}`)
			return
		}
		// One HTTP request owns one tool slot and one usage record. The SDK
		// otherwise accepts legacy batches when the version header is absent.
		if bytes.TrimSpace(body)[0] == '[' {
			http.Error(w, "batch requests are not supported", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestKey{}, r.Context())))
	})
}
