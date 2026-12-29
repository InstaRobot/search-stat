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
		json.NewEncoder(os.Stderr).Encode(map[string]string{"status": "invalid_config", "field": err.Error()})
		os.Exit(1)
	}
	s := newServer(ctx, cfg, provider.NewClient(cfg.Wordstat.Key), os.Stderr)
	if serve(ctx, s) != nil {
		os.Stderr.WriteString("{\"status\":\"server_error\"}\n")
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
			s.Close()
			return err
		}
		if err := <-done; err != http.ErrServerClosed {
			return err
		}
		return nil
	}
}

type client interface {
	wordstat.Client
	trends.Client
}

func newServer(ctx context.Context, cfg *config.Config, c client, logs io.Writer) *http.Server {
	tools := mcpserver.New(cfg, service.TopicsService{
		MetricsService: service.MetricsService{Client: c, Config: cfg.Wordstat, Now: time.Now},
		RSS:            c, FeedConfig: cfg.GoogleTrendsRSS,
	})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /live", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "live\n") })
	mux.HandleFunc("GET /ready", func(w http.ResponseWriter, _ *http.Request) {
		if ctx.Err() != nil {
			http.Error(w, "stopping", 503)
			return
		}
		io.WriteString(w, "ready\n")
	})
	slots := make(chan struct{}, 16)
	mux.Handle("/mcp", ops.Observe(logs, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ctx.Err() != nil {
			http.Error(w, "stopping", 503)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "busy", 429)
			return
		}
		call, cancel := context.WithTimeout(r.Context(), time.Minute)
		defer cancel()
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
		tools.ServeHTTP(w, r.WithContext(call))
	})))
	return &http.Server{Addr: cfg.Listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 65 * time.Second, IdleTimeout: 90 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
}
