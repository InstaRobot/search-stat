package budget

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/InstaRobot/search-stat/internal/model"
)

func TestMaximumWithoutDefault(t *testing.T) {
	q := NewLimiter(Policy{Maximum: new(int64(2))}, time.Now)
	l := Limits{}.NewLedger(q, "agent")
	reserve(t, l, Top)
	blocked(t, l, Top, model.BudgetExhausted)
}

func TestDailyLimit(t *testing.T) {
	now := time.Date(2026, 12, 30, 23, 59, 59, 0, time.UTC)
	q := NewLimiter(Policy{Daily: new(int64(2))}, func() time.Time { return now })
	agent := func() *Ledger { return Limits{}.NewLedger(q, "agent") }
	a := reserve(t, agent(), Top)
	blocked(t, agent(), Dynamics, model.BudgetExhausted)
	a.Release()
	a = reserve(t, agent(), Top)
	a.Send()
	a.Settle(Free)
	a = reserve(t, agent(), Top)
	a.Send()
	b := reserve(t, Limits{}.NewLedger(q, "other"), Top)
	b.Send()
	b.Settle(Uncertain)
	blocked(t, Limits{}.NewLedger(q, "other"), Top, model.BudgetExhausted)
	now = now.Add(time.Second)
	c := reserve(t, agent(), Top)
	c.Send()
	c.Settle(Charged)
	a.Settle(Free)
	blocked(t, agent(), Top, model.BudgetExhausted)
	reserve(t, agent(), Tree)
}

func TestConcurrentQuota(t *testing.T) {
	q := NewLimiter(Policy{Daily: new(int64(20))}, time.Now)
	var wg sync.WaitGroup
	var count atomic.Int32
	for range 100 {
		wg.Go(func() {
			l := Limits{}.NewLedger(q, "one")
			if r, code := l.Reserve(Top); code == "" {
				r.Send()
				r.Settle(Charged)
				count.Add(1)
			} else if code != model.BudgetExhausted || l.Usage().PaidCalls != 0 {
				t.Error(code)
			}
		})
	}
	wg.Wait()
	if count.Load() != 10 {
		t.Errorf("got %d requests", count.Load())
	}
}
