package web

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

// liveEnv is a Docker system whose container state a test changes between polls.
type liveEnv struct {
	*harness
	mu    sync.Mutex
	state string
	polls int
}

func newLiveEnv(t *testing.T) *liveEnv {
	e := &liveEnv{harness: newHarness(t), state: "running"}
	tok := e.signedIn()
	e.post("/widgets", url.Values{"csrf": {tok}, "act": {"save"}, "type_new": {"containers"}, "title_new": {"Containers"}})
	e.st.CreateTarget("Docker VM", "docker", map[string]string{"url": "http://10.0.0.1:2375"})
	e.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		e.mu.Lock()
		defer e.mu.Unlock()
		if checks.Live(ctx) {
			e.polls++
		}
		return checks.Result{Checked: time.Now(), Resources: []checks.Resource{{Name: "web", Type: "container", Status: e.state}}}
	}
	e.srv.Runner.ScanAll(context.Background(), "test")
	e.mu.Lock()
	e.polls = 0
	e.mu.Unlock()
	return e
}

func (e *liveEnv) pollCount() int { e.mu.Lock(); defer e.mu.Unlock(); return e.polls }

// With nobody looking and no alert rule that needs fresh state, the background poll costs nothing.
func TestLivePollSleepsWhenNobodyIsLooking(t *testing.T) {
	e := newLiveEnv(t)
	e.srv.Runner.LiveTick, e.srv.Runner.LiveFixed = 10*time.Millisecond, 20*time.Millisecond
	e.srv.Runner.SetActiveFor(100 * time.Millisecond)
	var wanted atomic.Bool
	e.srv.Runner.LiveWanted = wanted.Load
	time.Sleep(150 * time.Millisecond) // signing in counted as using the dashboard; let that lapse
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.srv.Runner.LiveLoop(ctx)
	time.Sleep(300 * time.Millisecond)
	if n := e.pollCount(); n != 0 {
		t.Fatalf("polled %d times with nobody looking", n)
	}
	// an alert rule that needs fresh state keeps it going
	wanted.Store(true)
	waitFor(t, "a poll for an alert rule", func() bool { return e.pollCount() > 0 })
	// ...and so does a person using the dashboard, for a while after their last page
	wanted.Store(false)
	e.srv.Runner.SetActiveFor(time.Minute)
	e.srv.Runner.Touch()
	n := e.pollCount()
	waitFor(t, "a poll while a person is active", func() bool { return e.pollCount() > n })
}

// A container that goes from running to exited shows as exited on the Overview within two intervals,
// with nobody pressing anything: the background poll reads it and the open page reloads on that interval.
func TestExitedContainerShowsOnOverviewWithinTwoIntervals(t *testing.T) {
	e := newLiveEnv(t)
	_, page, _ := e.get("/") // opening a page is what makes the poll run
	if !strings.Contains(page, "running") || strings.Contains(page, "exited") {
		t.Fatalf("expected a running container first: %.3000s", page)
	}
	// the page reloads on the live interval, with the one meta refresh tag
	if metas(page) != 1 || !strings.Contains(page, `content="60;url=`) {
		t.Errorf("the Overview must reload on the live interval with one meta tag, got %d: %.0s", metas(page), page)
	}
	const every = 100 * time.Millisecond
	e.srv.Runner.LiveTick, e.srv.Runner.LiveFixed = 10*time.Millisecond, every
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.srv.Runner.LiveLoop(ctx)
	e.mu.Lock()
	e.state = "exited"
	e.mu.Unlock()
	start := time.Now()
	waitFor(t, "exited on the Overview", func() bool {
		_, body, _ := e.get("/")
		return strings.Contains(body, "exited")
	})
	if d := time.Since(start); d > 2*every+500*time.Millisecond {
		t.Errorf("took %v for an interval of %v", d, every)
	}
}
