package budget

import (
	"sync"
	"testing"

	"github.com/InstaRobot/search-stat/internal/model"
)

func reserve(t *testing.T, l *Ledger, m Method) *Reservation {
	t.Helper()
	r, c := l.Reserve(m)
	if c != "" || r == nil {
		t.Fatalf("reserve %v: %s", m, c)
	}
	return r
}

func blocked(t *testing.T, l *Ledger, m Method, want model.Code) {
	t.Helper()
	if r, c := l.Reserve(m); r != nil || c != want {
		t.Fatalf("reserve %v = %v, %q, want %q", m, r, c, want)
	}
}

func TestExactBudget(t *testing.T) {
	l := New(new(int64(6)), 10)
	for _, m := range []Method{Top, Dynamics} {
		r := reserve(t, l, m)
		if !r.Send() || !r.Settle(Charged) {
			t.Fatal("charge failed")
		}
	}
	last := reserve(t, l, Top)
	blocked(t, l, Top, model.BudgetExhausted)
	u := l.Usage()
	if u.PaidCalls != 2 || u.EstimatedKopecks != 4 || *u.RemainingKopecks != 0 {
		t.Fatalf("pending: %+v", u)
	}
	if !last.Send() || !last.Settle(Charged) {
		t.Fatal("last call failed")
	}
	u = l.Usage()
	if u.Top != 2 || u.Dynamics != 1 || u.PaidCalls != 3 || u.EstimatedKopecks != 6 || *u.RemainingKopecks != 0 || u.Uncertain || u.Currency != "RUB" {
		t.Fatalf("final: %+v", u)
	}
}

func TestUnlimitedMoney(t *testing.T) {
	l := New(nil, 1000)
	for range 1000 {
		r := reserve(t, l, Distribution)
		if !r.Send() || !r.Settle(Charged) {
			t.Fatal("charge failed")
		}
	}
	blocked(t, l, Top, model.CallLimit)
	if u := l.Usage(); u.Distribution != 1000 || u.EstimatedKopecks != 5000 || u.RemainingKopecks != nil {
		t.Fatalf("%+v", u)
	}
}

func TestFreeMethods(t *testing.T) {
	l := New(new(int64), 1)
	blocked(t, l, Top, model.BudgetExhausted)
	blocked(t, l, Method(99), model.InvalidArgument)
	for _, m := range []Method{Tree, RSS} {
		r := reserve(t, l, m)
		if !r.Send() || !r.Settle(Free) {
			t.Fatal("free call failed")
		}
	}
	if u := l.Usage(); u.Tree != 1 || u.RSS != 1 || u.PaidCalls != 0 || u.EstimatedKopecks != 0 {
		t.Fatalf("%+v", u)
	}
}

func TestReleaseAndNonBillableResponse(t *testing.T) {
	l := New(new(int64(5)), 1)
	r := reserve(t, l, Distribution)
	if r.Settle(Charged) || !r.Release() || r.Send() || r.Release() {
		t.Fatal("invalid cancellation transition")
	}
	r = reserve(t, l, Distribution)
	blocked(t, l, Top, model.CallLimit)
	if !r.Send() || r.Send() || r.Release() || !r.Settle(Free) || r.Settle(Free) {
		t.Fatal("invalid sent transition")
	}
	blocked(t, l, Dynamics, model.CallLimit)
	if u := l.Usage(); u.PaidCalls != 1 || u.EstimatedKopecks != 0 || *u.RemainingKopecks != 5 {
		t.Fatalf("%+v", u)
	}
}

func TestUncertain(t *testing.T) {
	l := New(new(int64(6)), 3)
	r := reserve(t, l, Distribution)
	if !r.Send() || !r.Settle(Uncertain) || r.Settle(Free) {
		t.Fatal("invalid settlement")
	}
	blocked(t, l, Top, model.BudgetExhausted)
	if u := l.Usage(); !u.Uncertain || u.EstimatedKopecks != 5 || *u.RemainingKopecks != 1 {
		t.Fatalf("%+v", u)
	}
}

func TestConcurrentReservations(t *testing.T) {
	for _, l := range []*Ledger{New(nil, 3), New(new(int64(6)), 100)} {
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 100 {
			wg.Go(func() {
				<-start
				r, c := l.Reserve(Top)
				if c == "" && (!r.Send() || !r.Settle(Charged)) {
					t.Error("charge failed")
				}
				_ = l.Usage()
			})
		}
		close(start)
		wg.Wait()
		if u := l.Usage(); u.PaidCalls != 3 || u.EstimatedKopecks != 6 {
			t.Fatalf("%+v", u)
		}
	}
}

func TestUsageSnapshot(t *testing.T) {
	limit := int64(4)
	l := New(&limit, 2)
	limit = 0
	before := l.Usage()
	*before.RemainingKopecks = 50
	blocked(t, l, Distribution, model.BudgetExhausted)
	r := reserve(t, l, Top)
	if !r.Send() || !r.Settle(Uncertain) {
		t.Fatal("settlement failed")
	}
	r = reserve(t, l, Top)
	if !r.Send() || !r.Settle(Free) {
		t.Fatal("refund failed")
	}
	u := l.Usage()
	warnings := u.AppendWarning(nil)
	if len(warnings) != 1 || warnings[0].Code != model.CostUncertain || *u.RemainingKopecks != 2 || len(before.AppendWarning(nil)) != 0 {
		t.Fatalf("%+v", u)
	}
}
