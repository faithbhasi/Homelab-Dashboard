package web

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

// TestServeForBrowser starts the app with a signed-in session and a slow fake job, writes the address and the
// session cookie to $UPDMON_BROWSER_INFO and keeps running for $UPDMON_BROWSER_SECS seconds, so a real browser can
// look at it (see e2e/browser/livelog.js). It does nothing unless both are set.
func TestServeForBrowser(t *testing.T) {
	info, secs := os.Getenv("UPDMON_BROWSER_INFO"), os.Getenv("UPDMON_BROWSER_SECS")
	if info == "" || secs == "" {
		t.Skip("set UPDMON_BROWSER_INFO and UPDMON_BROWSER_SECS to serve the app for a browser")
	}
	n, _ := strconv.Atoi(secs)
	h := newHarness(t)
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result { // a check takes a moment and finds one update
		time.Sleep(2 * time.Second)
		return checks.Result{Checked: time.Now(), System: kind, Installed: "Docker 29", Pending: []string{"web: newer image"}}
	}
	h.login()
	tid, _ := h.st.CreateTarget("Docker-VM", "docker", map[string]string{"url": "http://proxy"})
	j := &jobs.Job{Name: "Update Docker-VM", Kind: jobs.KindContainer, TargetID: tid, Action: "update", Subject: "web", Label: "apt upgrade on Docker-VM", Trust: jobs.TrustManual,
		State: jobs.Running, When: jobs.When{Mode: jobs.ModeNow}, Params: map[string]string{"commands": "apt-get upgrade -y"}}
	h.st.SaveJob(j)
	var cookie string
	for _, c := range h.c.Jar.Cookies(mustURL(h.ts.URL)) {
		cookie += c.Name + "=" + c.Value + "\n"
	}
	os.WriteFile(info, []byte(h.ts.URL+"\n"+itoa(j.ID)+"\n"+cookie), 0o600)
	go func() { // output arrives slowly, a line every 250 ms, then the job ends; it starts once the browser has the page
		for {
			if _, err := os.Stat(info + ".go"); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		for i := 1; i <= 40; i++ {
			time.Sleep(250 * time.Millisecond)
			h.st.AddLog(j.ID, "out", "Unpacking package-"+strconv.Itoa(i)+" ...")
		}
		j.State = jobs.Done
		h.st.SaveJob(j)
	}()
	time.Sleep(time.Duration(n) * time.Second)
}
