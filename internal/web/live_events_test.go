package web

import (
	"context"
	"net/http"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

var bareRefresh = regexp.MustCompile(`(?s)<meta http-equiv="refresh"`)

// stripNoscript removes <noscript>…</noscript>, the only place a meta refresh may remain.
func stripNoscript(s string) string {
	return regexp.MustCompile(`(?s)<noscript>.*?</noscript>`).ReplaceAllString(s, "")
}

func TestLivePagesNeverReloadThemselves(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.st.CreateTarget("Docker-VM", "docker", map[string]string{"url": "http://proxy"})
	slow := make(chan struct{})
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		<-slow
		return checks.Result{System: kind, Checked: time.Now()}
	}
	if !h.srv.Runner.StartScanAll("t") {
		t.Fatal("scan must start")
	}
	for _, p := range []string{"/", "/systems", "/automation"} {
		_, body, _ := h.get(p)
		if bareRefresh.MatchString(stripNoscript(body)) {
			t.Errorf("%s reloads itself while a check runs; only <noscript> may do that", p)
		}
		if !strings.Contains(body, `<main id="live"`) || !strings.Contains(body, "/static/livepage.js") {
			t.Errorf("%s must open the live stream", p)
		}
		if !strings.Contains(body, `<noscript><meta http-equiv="refresh"`) {
			t.Errorf("%s needs its no-JavaScript fallback while a check runs", p)
		}
	}
	_, body, _ := h.get("/")
	if !strings.Contains(body, "Checking for updates") || !strings.Contains(body, `class="spin"`) {
		t.Error("the check widget must show the animation while a check runs")
	}
	close(slow)
	for i := 0; i < 200 && h.srv.Runner.Running(); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	_, body, _ = h.get("/")
	if strings.Contains(body, "Checking for updates") || !strings.Contains(body, "Last checked") {
		t.Error("when the check is over the widget shows when it ran")
	}
	// the Check now form is sent in the background
	if !strings.Contains(body, `action="/scan" data-live-form`) {
		t.Error("Check now must be a background form")
	}
}

func TestLiveEventsAnnounceChangesNeedASessionAndStop(t *testing.T) {
	h := newHarness(t)
	h.login()
	tid, _ := h.st.CreateTarget("Docker-VM", "docker", map[string]string{"url": "http://proxy"})
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	resp, ch := h.openStream(ctx, "/live/events", nil)
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	waitLine(t, ch, "retry:")
	// a job moves: the page is told
	j := &jobs.Job{Name: "Update", Kind: jobs.KindContainer, TargetID: tid, Action: "update", Subject: "web", Label: "Update", Trust: jobs.TrustManual,
		State: jobs.Running, When: jobs.When{Mode: jobs.ModeNow}, Params: map[string]string{}}
	h.st.SaveJob(j)
	waitLine(t, ch, "event: change")
	// a check finishes: told again
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		return checks.Result{System: kind, Checked: time.Now()}
	}
	h.srv.Runner.StartScanAll("t")
	waitLine(t, ch, "event: change")
	resp.Body.Close()
	cancel()
	for i := 0; i < 150 && runtime.NumGoroutine() > before+2; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before+2 {
		t.Fatalf("goroutines leaked: %d before, %d after", before, n)
	}
	anon := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r2, err := anon.Get(h.ts.URL + "/live/events")
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Body.Close()
	if r2.StatusCode == 200 {
		t.Fatal("the live stream must need a session")
	}
}

func TestAJobPageWithAStreamIsNotSwappedUnderIt(t *testing.T) {
	h := newHarness(t)
	h.login()
	j := h.streamJob(jobs.Running)
	_, body, _ := h.get("/jobs/" + itoa(j.ID))
	if strings.Contains(body, "livepage.js") {
		t.Fatal("the job page streams its own log; swapping the page would clobber it")
	}
}
