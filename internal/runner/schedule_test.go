package runner

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// Changing the nightly time in Settings must take effect now, not after the next scan.
func TestScheduleFollowsAChangedTime(t *testing.T) {
	r, _, res := setup(t)
	addTarget(t, r, "homelab", "needs-secret")
	res["homelab"] = checks.Result{}
	var scans atomic.Int32
	inner := r.Check
	r.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		scans.Add(1)
		return inner(ctx, kind, cfg, secret)
	}
	clk := &fakeClock{t: time.Date(2026, 12, 7, 9, 0, 0, 0, time.Local)}
	r.Now, r.Poll = clk.Now, 5*time.Millisecond
	r.Store.SetSetting("scan_time", "23:00")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.Schedule(ctx)

	time.Sleep(100 * time.Millisecond)
	if scans.Load() != 0 {
		t.Fatal("scanned long before the set time")
	}
	r.Store.SetSetting("scan_time", "09:30")
	time.Sleep(100 * time.Millisecond) // the schedule notices the change
	clk.Set(time.Date(2026, 12, 7, 9, 31, 0, 0, time.Local))
	waitFor(t, "a scan at the new time", func() bool { return scans.Load() == 1 })

	// let that scan finish and the schedule aim at tomorrow before the clock moves again
	waitFor(t, "the scan to finish", func() bool { return !r.Running() && !r.Last.IsZero() })
	time.Sleep(100 * time.Millisecond)
	if scans.Load() != 1 {
		t.Fatalf("scanned %d times, want once until tomorrow", scans.Load())
	}
	clk.Set(time.Date(2026, 12, 8, 9, 31, 0, 0, time.Local))
	waitFor(t, "the next day's scan", func() bool { return scans.Load() == 2 })
}
