// Package budget tracks provider usage for a single tool call.
package budget

import (
	"math"
	"sync"

	"github.com/InstaRobot/search-stat/internal/model"
)

type Method uint8

const (
	Top Method = iota + 1
	Dynamics
	Distribution
	Tree
	RSS
)

// MetricKopecks is the price of one Top or Dynamics request.
const MetricKopecks = 2

type Outcome uint8

const (
	Uncertain Outcome = iota
	Charged
	Free
)

type Usage struct {
	Top              int    `json:"top"`
	Dynamics         int    `json:"dynamics"`
	Distribution     int    `json:"distribution"`
	Tree             int    `json:"tree"`
	RSS              int    `json:"rss"`
	PaidCalls        int    `json:"paid_calls"`
	EstimatedKopecks int64  `json:"estimated_kopecks"`
	Currency         string `json:"currency"`
	Uncertain        bool   `json:"uncertain"`
	RemainingKopecks *int64 `json:"remaining_kopecks"`
}

func (u Usage) AppendWarning(issues []model.Issue) []model.Issue {
	if u.Uncertain {
		return append(issues, model.Issue{Code: model.CostUncertain, Source: model.Service, Message: "Final charge is unknown"})
	}
	return issues
}

func (u *Usage) refund(price int64) {
	if u.RemainingKopecks != nil {
		*u.RemainingKopecks += price
	}
}

type Ledger struct {
	mu      sync.Mutex
	usage   Usage
	slots   int
	limiter *Limiter
	agent   string
}

// Limits distinguishes omitted limits from an explicit zero in tool arguments.
type Limits struct {
	Kopecks *int64 `json:"budget_kopecks,omitempty"`
	Calls   *int   `json:"max_paid_calls,omitempty"`
}

func (l Limits) NewLedger(q *Limiter, agent string) *Ledger {
	if l.Kopecks == nil {
		l.Kopecks = q.policy.Default
	}
	if ceiling := q.policy.Maximum; ceiling != nil && (l.Kopecks == nil || *l.Kopecks > *ceiling) {
		l.Kopecks = ceiling
	}
	calls := math.MaxInt
	if l.Calls != nil {
		calls = *l.Calls
	}
	ledger := New(l.Kopecks, calls)
	ledger.limiter, ledger.agent = q, agent
	return ledger
}

// New accepts nil for an unlimited monetary budget. The paid call limit is independent.
func New(kopecks *int64, maxPaidCalls int) *Ledger {
	l := &Ledger{slots: maxPaidCalls}
	l.usage.Currency = "RUB"
	if kopecks != nil {
		l.usage.RemainingKopecks = new(*kopecks)
	}
	return l
}

func (l *Ledger) Usage() Usage {
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.usage
	if u.RemainingKopecks != nil {
		u.RemainingKopecks = new(*u.RemainingKopecks)
	}
	return u
}

// MetricCapacity is a snapshot for scheduling only. Reserve still checks all
// limits at dispatch, including the shared daily balance.
func (l *Ledger) MetricCapacity() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	capacity := l.slots
	if remaining := l.usage.RemainingKopecks; remaining != nil {
		capacity = int(min(int64(capacity), *remaining/MetricKopecks))
	}
	return capacity
}

type state uint8

const (
	reserved state = iota
	sent
	closed
)

type Reservation struct {
	ledger *Ledger
	count  *int
	price  int64
	status *state
	daily  *balance
}

// Reserve holds both money and a paid call slot. Callers deduplicate before reserving.
func (l *Ledger) Reserve(m Method) (*Reservation, model.Code) {
	return l.reserve(m, true)
}

// Check is a snapshot before optional free lookups. Reserve rechecks before dispatch.
func (l *Ledger) Check(m Method) model.Code {
	_, code := l.reserve(m, false)
	return code
}

func (l *Ledger) reserve(m Method, hold bool) (*Reservation, model.Code) {
	l.mu.Lock()
	defer l.mu.Unlock()
	u := &l.usage
	r := &Reservation{ledger: l, status: new(state)}
	switch m {
	case Top:
		r.count, r.price = &u.Top, MetricKopecks
	case Dynamics:
		r.count, r.price = &u.Dynamics, MetricKopecks
	case Distribution:
		r.count, r.price = &u.Distribution, 5
	case Tree:
		r.count = &u.Tree
	case RSS:
		r.count = &u.RSS
	default:
		return nil, model.InvalidArgument
	}
	if r.price > 0 {
		if l.slots <= 0 {
			return nil, model.CallLimit
		}
		if u.RemainingKopecks != nil && *u.RemainingKopecks < r.price {
			return nil, model.BudgetExhausted
		}
		var ok bool
		r.daily, ok = l.limiter.take(l.agent, r.price, hold)
		if !ok {
			return nil, model.BudgetExhausted
		}
		if hold {
			if u.RemainingKopecks != nil {
				*u.RemainingKopecks -= r.price
			}
			l.slots--
		}
	}
	return r, ""
}

// Release cancels an unsent call and returns its slot and money.
func (r *Reservation) Release() bool {
	l := r.ledger
	l.mu.Lock()
	defer l.mu.Unlock()
	if *r.status != reserved {
		return false
	}
	*r.status = closed
	if r.price > 0 {
		l.slots++
		r.refund()
	}
	return true
}

// Send commits the slot immediately before dispatch. Until settlement, count the full price.
func (r *Reservation) Send() bool {
	l := r.ledger
	l.mu.Lock()
	defer l.mu.Unlock()
	if *r.status != reserved {
		return false
	}
	*r.status = sent
	*r.count++
	if r.price > 0 {
		l.usage.PaidCalls++
		l.usage.EstimatedKopecks += r.price
	}
	return true
}

// Settle finalizes a sent call once. Only confirmed non-billable responses refund money.
func (r *Reservation) Settle(outcome Outcome) bool {
	l := r.ledger
	l.mu.Lock()
	defer l.mu.Unlock()
	if *r.status != sent || outcome > Free {
		return false
	}
	*r.status = closed
	u := &l.usage
	switch outcome {
	case Free:
		u.EstimatedKopecks -= r.price
		r.refund()
	case Uncertain:
		if r.price > 0 {
			u.Uncertain = true
		}
	}
	return true
}
