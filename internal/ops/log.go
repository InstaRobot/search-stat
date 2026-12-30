// Package ops records only fixed identifiers and numeric request metrics.
package ops

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/InstaRobot/search-stat/internal/budget"
	"github.com/InstaRobot/search-stat/internal/model"
)

type eventKey struct{}
type event struct {
	AgentIndex       int          `json:"agent_index,omitempty"`
	PaidCalls        int          `json:"paid_calls"`
	EstimatedKopecks int64        `json:"estimated_kopecks"`
	Uncertain        bool         `json:"uncertain"`
	DeliveryFailed   bool         `json:"delivery_failed,omitempty"`
	RequestID        string       `json:"request_id"`
	Tool             string       `json:"tool,omitempty"`
	Status           model.Status `json:"status,omitempty"`
	HTTP             int          `json:"http_status"`
	Bytes            int          `json:"bytes"`
	Duration         int64        `json:"duration_ms"`
	Wait             int64        `json:"queue_us"`
	Top              int          `json:"top"`
	Dynamics         int          `json:"dynamics"`
	Distribution     int          `json:"distribution"`
	Tree             int          `json:"tree"`
	RSS              int          `json:"rss"`
}
type trace struct {
	sync.Mutex
	event
}

// Identify the configured principal by position, never by key or free text.
func Agent(ctx context.Context, index int) {
	if t, ok := ctx.Value(eventKey{}).(*trace); ok {
		t.Lock()
		t.AgentIndex = index
		t.Unlock()
	}
}

func Record(ctx context.Context, tool string, status model.Status, u budget.Usage) {
	t, _ := ctx.Value(eventKey{}).(*trace)
	if t == nil {
		return
	}
	t.Lock()
	defer t.Unlock()
	switch tool {
	case "search_capabilities", "keyword_ideas", "keyword_metrics", "topic_candidates", "keyword_regions", "google_trending_now":
		t.Tool = tool
	}
	switch status {
	case model.OK, model.Partial, model.Error:
		t.Status = status
	}
	t.PaidCalls, t.EstimatedKopecks, t.Uncertain = u.PaidCalls, u.EstimatedKopecks, u.Uncertain
	t.Top, t.Dynamics, t.Distribution, t.Tree, t.RSS = u.Top, u.Dynamics, u.Distribution, u.Tree, u.RSS
}
func Queue(ctx context.Context, d time.Duration) {
	if t, ok := ctx.Value(eventKey{}).(*trace); ok {
		t.Lock()
		t.Wait += d.Microseconds()
		t.Unlock()
	}
}

type response struct {
	http.ResponseWriter
	code, size int
	failed     bool
}

func (w *response) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *response) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *response) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = 200
	}
	n, err := w.ResponseWriter.Write(b)
	w.size += n
	w.failed = w.failed || err != nil || n != len(b)
	return n, err
}

// Bound memory by recording latency in 10 ms buckets up to the HTTP write timeout.
type totals struct {
	count    uint64
	buckets  [6501]uint64
	P95      int                     `json:"p95_ms"`
	QueueUS  int64                   `json:"queue_us"`
	Statuses map[model.Status]uint64 `json:"statuses"`
}

func (s *totals) add(e event) {
	if s.Statuses == nil {
		s.Statuses = make(map[model.Status]uint64)
	}
	s.Statuses[e.Status]++
	s.QueueUS += e.Wait
	s.count++
	s.buckets[min((e.Duration+9)/10, 6500)]++
	var seen uint64
	for i, n := range s.buckets {
		seen += n
		if seen >= s.count-s.count/20 {
			s.P95 = i * 10
			break
		}
	}
}

func Observe(out io.Writer, next http.Handler) http.Handler {
	var mu sync.Mutex
	var stats totals
	enc := json.NewEncoder(out)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		t := &trace{event: event{RequestID: rand.Text()}}
		rw := &response{ResponseWriter: w}
		next.ServeHTTP(rw, r.WithContext(context.WithValue(r.Context(), eventKey{}, t)))
		t.Lock()
		e := t.event
		t.Unlock()
		e.HTTP, e.Bytes, e.Duration = rw.code, rw.size, time.Since(start).Milliseconds()
		if rw.failed || e.Status != "" && rw.size == 0 {
			e.DeliveryFailed = true
			e.Status = model.Error
		}
		mu.Lock()
		defer mu.Unlock()
		if e.Status != "" {
			stats.add(e)
		}
		// The HTTP response is complete. Never log a writer error or its payload.
		_ = enc.Encode(struct {
			event
			Process *totals `json:"process"`
		}{e, &stats})
	})
}
