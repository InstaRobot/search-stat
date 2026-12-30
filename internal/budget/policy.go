package budget

import (
	"sync"
	"time"
)

// Policy is optional. Zero is an explicit prohibition, nil leaves a limit unset.
type Policy struct {
	Default *int64 `json:"default_budget_kopecks,omitempty"`
	Maximum *int64 `json:"max_budget_kopecks,omitempty"`
	Daily   *int64 `json:"daily_budget_kopecks,omitempty"`
}

// Limiter lives for the lifetime of one MCP server. Each authenticated ID has
// its own UTC day balance. The fixed list of agents bounds the size of daily.
type Limiter struct {
	policy Policy
	now    func() time.Time
	mu     sync.Mutex
	daily  map[string]*balance
}

type balance struct {
	day  time.Time
	left int64
}

func NewLimiter(p Policy, now func() time.Time) *Limiter {
	return &Limiter{policy: p, now: now, daily: make(map[string]*balance)}
}

// Lock order is always Ledger then Limiter. A reservation keeps its original
// balance so that a late refund cannot raise a new day's spending limit.
func (q *Limiter) take(agent string, price int64, hold bool) (*balance, bool) {
	if q == nil || q.policy.Daily == nil {
		return nil, true
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	day := q.now().UTC().Truncate(24 * time.Hour)
	b := q.daily[agent]
	if b == nil || day.After(b.day) {
		b = &balance{day: day, left: *q.policy.Daily}
		q.daily[agent] = b
	}
	if b.left < price {
		return nil, false
	}
	if hold {
		b.left -= price
	}
	return b, true
}

func (r *Reservation) refund() {
	r.ledger.usage.refund(r.price)
	if r.daily != nil {
		q := r.ledger.limiter
		q.mu.Lock()
		r.daily.left += r.price
		q.mu.Unlock()
	}
}
