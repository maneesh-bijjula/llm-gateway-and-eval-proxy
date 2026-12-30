package limiter

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestConcurrentBudgetNeverOverspends(t *testing.T) {
	m := New(500, 0.05) // exact room for 5 requests of $0.01 each
	var allowed atomic.Int64
	var blocked atomic.Int64

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := m.CheckAndReserve("burst-tenant", 0.01)
			if d.Allowed {
				allowed.Add(1)
			} else {
				blocked.Add(1)
			}
		}()
	}
	wg.Wait()

	if allowed.Load() != 5 {
		t.Fatalf("expected exactly 5 allowed reservations under $0.05 cap, got %d (blocked=%d)", allowed.Load(), blocked.Load())
	}
	if blocked.Load() != 45 {
		t.Fatalf("expected 45 blocked reservations, got %d", blocked.Load())
	}
}

func TestSettleSpendReleasesUnusedReservation(t *testing.T) {
	m := New(100, 0.02)
	if d := m.CheckAndReserve("t-settle", 0.02); !d.Allowed {
		t.Fatalf("initial reserve failed: %s", d.Reason)
	}
	if d := m.CheckAndReserve("t-settle", 0.005); d.Allowed {
		t.Fatal("expected exhausted reservation to block second call")
	}
	m.SettleSpend("t-settle", 0.02, 0.004)
	if d := m.CheckAndReserve("t-settle", 0.015); !d.Allowed {
		t.Fatalf("expected released budget to allow $0.015, got %s", d.Reason)
	}
}
