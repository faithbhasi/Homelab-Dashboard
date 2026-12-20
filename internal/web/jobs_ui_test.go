package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

func (h *harness) login() []byte {
	sec, _ := h.setupAdmin()
	tok := h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.signIn(sec, 30)
	u, _ := h.st.UserByName("admin")
	h.st.SetUserTOTPStep(u.ID, 0)
	return sec
}

func TestJobsPageLiveLogAndCancel(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	tid, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy"})
	j := &jobs.Job{Name: "Update web", Kind: jobs.KindContainer, TargetID: tid, Action: "update", Subject: "web", Label: "Update web on VM", Trust: jobs.TrustManual,
		State: jobs.Running, When: jobs.When{Mode: jobs.ModeNow}, Params: map[string]string{"commands": "docker compose pull web"}}
	h.st.SaveJob(j)
	h.st.AddLog(j.ID, "info", "Pulling web")
	h.st.AddLog(j.ID, "error", "oops <script>")
	id := itoa(j.ID)
	_, body, _ := h.get("/jobs/" + id)
	for _, want := range []string{"Update web", "Pulling web", "http-equiv=\"refresh\"", "docker compose pull web", "oops &lt;script&gt;", "running"} {
		if !strings.Contains(body, want) {
			t.Errorf("job drawer lacks %q", want)
		}
	}
	// finished: no more refreshing
	j.State = jobs.Done
	h.st.SaveJob(j)
	if _, body, _ = h.get("/jobs/" + id); strings.Contains(body, "http-equiv=\"refresh\"") {
		t.Error("a finished job must not refresh")
	}
	if c, _, _ := h.get("/jobs/9999"); c != 404 {
		t.Errorf("missing job: %d", c)
	}
	// cancelling an armed job needs the password and a fresh code
	j.State = jobs.Armed
	h.st.SaveJob(j)
	tok := h.csrf("/jobs")
	if c, _, _ := h.post("/jobs/"+id+"/cancel", url.Values{"csrf": {tok}, "password": {"nope nope nope nope"}, "code": {auth.TOTP(sec, time.Now().Unix(), 6)}}); c != 401 {
		t.Fatalf("wrong password: %d", c)
	}
	if got, _ := h.st.Job(j.ID); got.State != jobs.Armed {
		t.Fatal("cancelled without a valid password")
	}
	if c, _, _ := h.post("/jobs/"+id+"/cancel", url.Values{"csrf": {tok}, "password": {goodPW}, "code": {auth.TOTP(sec, time.Now().Unix(), 6)}}); c != 303 {
		t.Fatalf("cancel: %d", c)
	}
	if got, _ := h.st.Job(j.ID); got.State != jobs.Cancelled {
		t.Fatalf("state %s", got.State)
	}
	if _, a, _ := h.get("/audit"); !strings.Contains(a, "job-cancelled") || !strings.Contains(a, "job-cancel-denied") {
		t.Fatal("audit")
	}
}
