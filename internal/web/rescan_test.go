package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

// After an update job finishes, the system is checked again, so the Overview stops showing the updates it
// has just installed. The page itself must not be cached either.
func TestOverviewFollowsAJobThatFinishes(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	id, _ := h.st.CreateTarget("Docker VM", "docker", map[string]string{"url": "http://10.0.0.1:2375"})
	pending := []string{"nginx 1 -> 2", "redis 6 -> 7"}
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		return checks.Result{System: kind, Pending: pending}
	}
	h.srv.Runner.ScanAll(context.Background(), "test")
	_, body, _ := h.get("/")
	if !strings.Contains(body, "2 updates waiting") {
		t.Fatalf("setup: the overview should show 2 waiting: %.300s", body)
	}
	pending = nil // the job installed them
	if h.srv.Sched.Engine.After == nil {
		t.Fatal("the engine has no hook for finished jobs")
	}
	rescanWait = 10 * time.Millisecond
	h.srv.Sched.Engine.After(jobs.Job{Kind: jobs.KindContainer, TargetID: id, Label: "update"})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, b, _ := h.get("/"); !strings.Contains(b, "2 updates waiting") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	resp, err := h.c.Get(h.ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	_, body, _ = h.read(resp)
	if strings.Contains(body, "2 updates waiting") {
		t.Fatal("the overview still shows the updates that were installed")
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Error("the overview must not be cached")
	}
}

func TestRescanSkipsJobsThatDoNotChangeUpdates(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	n := 0
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		n++
		return checks.Result{System: kind}
	}
	id, _ := h.st.CreateTarget("Docker VM", "docker", map[string]string{"url": "http://10.0.0.1:2375"})
	h.srv.rescanAfter(jobs.Job{Kind: jobs.KindScript, TargetID: id})
	h.srv.rescanAfter(jobs.Job{Kind: jobs.KindOS})
	if n != 0 {
		t.Errorf("scanned %d times for jobs that change no updates", n)
	}
}
