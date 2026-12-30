package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/mcpserver"
	"github.com/InstaRobot/search-stat/internal/ops"
	"github.com/InstaRobot/search-stat/internal/provider"
	"github.com/InstaRobot/search-stat/internal/service"
	"github.com/InstaRobot/search-stat/internal/trends"
	"github.com/InstaRobot/search-stat/internal/wordstat"
)

func main() {
	log.SetOutput(io.Discard)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := config.Load()
	if err != nil {
		// Load returns only fixed field names, never a value or path.
		_ = json.NewEncoder(os.Stderr).Encode(map[string]string{"status": "invalid_config", "field": err.Error()})
		os.Exit(1)
	}
	s := newServer(ctx, cfg, provider.NewClient(cfg.Wordstat.Key), os.Stderr)
	if serve(ctx, s) != nil {
		_, _ = os.Stderr.WriteString("{\"status\":\"server_error\"}\n")
		os.Exit(1)
	}
}

func serve(ctx context.Context, s *http.Server) error {
	done := make(chan error, 1)
	go func() { done <- s.ListenAndServe() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.Shutdown(shutdown); err != nil {
			_ = s.Close() // Keep the original shutdown failure.
			return err
		}
		if err := <-done; err != http.ErrServerClosed {
			return err
		}
		return nil
	}
}

func startupWarnings(cfg *config.Config, w io.Writer) {
	enc := json.NewEncoder(w)
	warn := func(code string) { _ = enc.Encode(map[string]string{"status": "warning", "code": code}) }
	for _, agent := range cfg.Agents {
		if len(agent.Key) < 32 {
			warn("short_agent_token")
			break
		}
	}
	if cfg.Wordstat.Enabled && (cfg.Limits.Default == nil || cfg.Limits.Maximum == nil || cfg.Limits.Daily == nil) {
		warn("wordstat_limits_missing")
	}
	if _, file := os.LookupEnv("SEARCH_STAT_CONFIG"); file {
		for _, name := range []string{"DEFAULT_BUDGET_KOPECKS", "MAX_BUDGET_KOPECKS", "DAILY_BUDGET_KOPECKS"} {
			if _, set := os.LookupEnv(name); set {
				warn("environment_limits_ignored")
				break
			}
		}
	}
}

type client interface {
	wordstat.Client
	trends.Client
}

func newServer(ctx context.Context, cfg *config.Config, c client, logs io.Writer) *http.Server {
	startupWarnings(cfg, logs)
	tools := mcpserver.NewWithShutdown(ctx, cfg, service.TopicsService{
		MetricsService: service.MetricsService{Client: c, Config: cfg.Wordstat, Now: time.Now},
		RSS:            c, FeedConfig: cfg.GoogleTrendsRSS,
	})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /live", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "live\n") })
	mux.HandleFunc("GET /ready", func(w http.ResponseWriter, _ *http.Request) {
		if ctx.Err() != nil {
			http.Error(w, "stopping", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ready\n")
	})
	mux.Handle("/mcp", ops.Observe(logs, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ctx.Err() != nil {
			http.Error(w, "stopping", http.StatusServiceUnavailable)
			return
		}
		call, cancel := context.WithTimeout(r.Context(), time.Minute)
		defer cancel()
		tools.ServeHTTP(w, r.WithContext(call))
	})))
	return &http.Server{Addr: cfg.Listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 65 * time.Second, IdleTimeout: 90 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
}
