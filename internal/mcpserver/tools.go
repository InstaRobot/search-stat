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
	"sync"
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
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

//go:embed schemas.json
var schemas []byte

var serverInfo = &mcp.Implementation{Name: "search-stat", Version: buildinfo.Version}

func New(cfg *config.Config, s service.TopicsService) http.Handler {
	return NewWithShutdown(context.Background(), cfg, s)
}

// NewWithShutdown interrupts paid work while keeping the HTTP response
// alive long enough for the SDK to deliver partial data and usage.
func NewWithShutdown(shutdown context.Context, cfg *config.Config, s service.TopicsService) http.Handler {
	var contract struct{ Tools []*mcp.Tool }
	if err := json.Unmarshal(schemas, &contract); err != nil {
		panic(err)
	}
	tools := make(map[string]*mcp.Tool)
	for _, tool := range contract.Tools {
		tools[tool.Name] = tool
	}
	server := mcp.NewServer(serverInfo, &mcp.ServerOptions{
		Instructions:              "Сначала проверьте рынок через search_capabilities. Задавайте budget_kopecks или max_paid_calls для платных запросов. При partial проверьте issues, coverage и usage. Не повторяйте оплаченный пакет автоматически. Пропуск числа означает неизвестное значение. Google Trends RSS показывает текущие темы без месячной частотности.",
		Logger:                    slog.New(slog.DiscardHandler),
		SupportedProtocolVersions: []string{"2026-07-28", "2025-11-25"},
		// The six tools are static. Advertising list changes makes SDK clients
		// hold a request slot open for a subscription.
		Capabilities: &mcp.ServerCapabilities{
			Tools:   &mcp.ToolCapabilities{},
			Logging: &mcp.LoggingCapabilities{}, //nolint:staticcheck // SA1019: retain the SDK's logging capability for MCP 2025-11-25 clients.
		},
	})
	limiter := budget.NewLimiter(cfg.Limits, time.Now)
	register(server, limiter, tools["search_capabilities"], s.SearchCapabilities)
	register(server, limiter, tools["keyword_ideas"], s.KeywordIdeas)
	register(server, limiter, tools["keyword_metrics"], s.KeywordMetrics)
	register(server, limiter, tools["topic_candidates"], s.TopicCandidates)
	a := adapter{s}
	register(server, limiter, tools["keyword_regions"], a.regions)
	register(server, limiter, tools["google_trending_now"], a.trending)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Logger: slog.New(slog.DiscardHandler), Stateless: true, JSONResponse: true})
	mux := http.NewServeMux()
	mux.Handle("POST /mcp", access.Middleware(cfg, boundedBody(shutdown, len(cfg.Agents) > 1, handler)))
	return mux
}

func register[I any, O toolOutput](server *mcp.Server, limiter *budget.Limiter, tool *mcp.Tool, call func(context.Context, *budget.Ledger, I) O) {
	mcp.AddTool(server, tool, func(ctx context.Context, req *mcp.CallToolRequest, in I) (*mcp.CallToolResult, json.RawMessage, error) {
		// The SDK normalizes integer arguments before decoding the typed input.
		var ledger *budget.Ledger
		if limits, ok := any(in).(interface {
			NewLedger(*budget.Limiter, string) *budget.Ledger
		}); ok {
			ledger = limits.NewLedger(limiter, access.AgentID(ctx))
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
		data, status, err := encodeResult(safeCall(req.Params.Arguments, ledger, func() toolOutput { return call(ctx, ledger, in) }), maxResultBytes)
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

// The SDK runs tools in a separate goroutine, outside net/http's recovery.
// Never expose panic strings, stack traces or the original arguments.
func safeCall(args json.RawMessage, l *budget.Ledger, call func() toolOutput) (out toolOutput) {
	defer func() {
		if recover() != nil {
			var input struct{ Market string }
			_ = json.Unmarshal(args, &input)
			u := l.Usage()
			out = service.Result{Market: input.Market, RetrievedAt: time.Now().UTC().Format(time.RFC3339), Status: model.Error, Usage: u,
				Issues: u.AppendWarning([]model.Issue{{Code: model.InternalError, Source: model.Service, Message: "Tool execution interrupted. Check usage before retrying."}})}
		}
	}()
	return call()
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
	if code := wordstat.Preflight(a.Config, in.Market, l, budget.Distribution); code != "" {
		f = &provider.Failure{Code: code}
	} else {
		call := wordstat.NewCall(ctx, a.Client, l, a.Config, in.Market)
		rows, f = call.GetRegionsDistribution(in.Phrase, in.Match, in.Device, in.Level, in.Limit)
	}
	out := list(a.Now, l, in.Market, model.Wordstat, rows, f)
	out.Device, out.Phrase, out.Level = in.Device, in.Phrase, in.Level
	for _, row := range rows {
		if row.Count30D == nil {
			out.Status = model.Partial
			out.Issues = append(out.Issues, model.LookupIssue(model.Wordstat, model.MissingCount))
			break
		}
	}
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

func boundedBody(shutdown context.Context, shared bool, next http.Handler) http.Handler {
	active := &activeCalls{shared: shared, calls: make(map[*callHandle]struct{})}
	// Uploads and cancellations have their own limits, independent of active calls.
	uploads := make(chan struct{}, maxCalls)
	cancellations := make(chan struct{}, maxCalls)
	const cancelMethod = "notifications/cancelled"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || typ != "application/json" {
			http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
			return
		}
		// The header only selects a reader pool. The body and the SDK's 202
		// still determine cancellation. Legacy requests may lack the header,
		// so allow a brief burst of readers to drain before rejecting them.
		pending := uploads
		if r.Header.Get("Mcp-Method") == cancelMethod {
			pending = cancellations
		}
		select {
		case pending <- struct{}{}:
		case <-r.Context().Done():
			http.Error(w, "request cancelled", http.StatusRequestTimeout)
			return
		case <-time.After(100 * time.Millisecond):
			http.Error(w, "busy", http.StatusTooManyRequests)
			return
		}
		releasePending := sync.OnceFunc(func() { <-pending })
		defer releasePending()
		const limit = 256 << 10
		body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if len(body) > limit {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if !json.Valid(body) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"Parse error"}}`)
			return
		}
		// One HTTP request owns one tool slot and one usage record. The SDK
		// otherwise accepts legacy batches when the version header is absent.
		if bytes.TrimSpace(body)[0] == '[' {
			http.Error(w, "batch requests are not supported", http.StatusBadRequest)
			return
		}
		msg, _ := jsonrpc.DecodeMessage(body) // The SDK rejects invalid messages.
		req, _ := msg.(*jsonrpc.Request)
		response := &rpcResponse{ResponseWriter: w}
		if req != nil && !req.IsCall() && req.Method == cancelMethod {
			// A cancellation must be able to release a slot even at capacity.
			response.onAccepted = active.target(access.AgentID(r.Context()), req.Params)
		} else {
			ctx, release := active.begin(r.Context(), req)
			if release == nil {
				http.Error(w, "busy", http.StatusTooManyRequests)
				return
			}
			defer release()
			// Bound the work independently of the HTTP and proxy timeouts.
			ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
			defer cancel()
			stop := context.AfterFunc(shutdown, cancel)
			defer stop()
			if shutdown.Err() != nil {
				cancel()
			}
			releasePending() // The active call now accounts for this body.
			r = r.WithContext(context.WithValue(r.Context(), requestKey{}, ctx))
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(response, r)
		response.finish(req)
	})
}

// SDK v1.9.1 sends a plain HTTP 400 for unknown legacy methods and missing
// required params, which closes the client session. Capture only plain
// rejections. The SDK still validates HTTP headers and owns the method registry.
type rpcResponse struct {
	http.ResponseWriter
	rejection  *bytes.Buffer
	onAccepted context.CancelFunc
}

func (w *rpcResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *rpcResponse) WriteHeader(status int) {
	if status == http.StatusAccepted && w.onAccepted != nil {
		w.onAccepted()
	}
	if status == http.StatusBadRequest && w.Header().Get("Content-Type") == "text/plain; charset=utf-8" {
		w.rejection = new(bytes.Buffer)
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *rpcResponse) Write(p []byte) (int, error) {
	if w.rejection != nil {
		return w.rejection.Write(p)
	}
	return w.ResponseWriter.Write(p)
}

func (w *rpcResponse) finish(req *jsonrpc.Request) {
	if w.rejection == nil {
		return
	}
	if data := protocolError(w.rejection.Bytes(), req); data != nil {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.ResponseWriter.Write(data)
		return
	}
	w.ResponseWriter.WriteHeader(http.StatusBadRequest)
	_, _ = w.ResponseWriter.Write(w.rejection.Bytes())
}

func protocolError(rejection []byte, req *jsonrpc.Request) []byte {
	if req == nil || !req.IsCall() {
		return nil
	}
	// Match only the pinned SDK's protocol rejections, leaving HTTP errors alone.
	var rpcErr *jsonrpc.Error
	switch {
	case bytes.HasPrefix(rejection, []byte("JSON RPC not handled: ")):
		rpcErr = &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "Method not found"}
	case len(req.Params) == 0 && string(bytes.TrimSpace(rejection)) == `invalid request: missing required "params"`:
		rpcErr = &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "Missing required params"}
	default:
		return nil
	}
	data, err := jsonrpc.EncodeMessage(&jsonrpc.Response{ID: req.ID, Error: rpcErr})
	if err != nil {
		return nil
	}
	return data
}
