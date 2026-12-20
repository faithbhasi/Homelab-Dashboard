package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

func TestAutomationHasThreeViewsAndOneNewButton(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	for _, p := range []string{"/automation", "/automation?view=scripts", "/automation?view=jobs", "/automation?view=updates", "/automation?view=list"} {
		_, body, _ := h.get(p)
		for _, want := range []string{">Schedules</a>", "Scripts &amp; patching</a>", ">Jobs</a>", `popovertarget="newmenu"`, `popovertarget="new-task"`, `popovertarget="new-script"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q", p, want)
			}
		}
		if strings.Count(body, ">New") != 1 && !strings.Contains(body, "New ▾") {
			t.Errorf("%s: expected a single New button", p)
		}
	}
	if c, _, to := h.get("/jobs"); c != 303 || to != "/automation?view=jobs" {
		t.Errorf("/jobs redirects to the Jobs view: %d %q", c, to)
	}
}

func TestScriptsViewFilters(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	for f, want := range map[string]struct{ patching, scripts bool }{"all": {true, true}, "scripts": {false, true}, "pending": {true, false}, "failed": {true, true}} {
		_, body, _ := h.get("/automation?view=scripts&f=" + f)
		if got := strings.Contains(body, "Pending updates</h3>"); got != want.patching {
			t.Errorf("f=%s patching shown=%v", f, got)
		}
		if got := strings.Contains(body, `<h3 class="sub">Scripts</h3>`); got != want.scripts {
			t.Errorf("f=%s scripts shown=%v", f, got)
		}
	}
	for _, opt := range []string{"All", "Scripts", "Pending updates", "Failed"} {
		if _, body, _ := h.get("/automation?view=scripts"); !strings.Contains(body, ">"+opt+"</option>") {
			t.Errorf("filter %q missing", opt)
		}
	}
}

func TestJobsViewShowsStartFailureAndRetry(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://x"})
	started := time.Now().Add(-2 * time.Hour).Truncate(time.Minute)
	j := &jobs.Job{Name: "Update web", Kind: jobs.KindContainer, TargetID: id, Action: "update", Subject: "web", Label: "Update web on VM", State: jobs.Failed,
		LastRun: started, Finished: started.Add(90 * time.Second), LastMsg: "pull failed\nsecond line", Created: started.Add(-time.Hour)}
	if err := h.st.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	h.st.AddLog(j.ID, "info", "Pulling the new image")
	h.st.AddLog(j.ID, "error", "registry said no")
	_, body, _ := h.get("/automation?view=jobs")
	for _, want := range []string{started.Format("Mon 2 Jan 15:04"), "VM", "Update web on VM", "1m30s", "Pulling the new image", "registry said no", `href="/jobs/`, "Retry", "/updates/start?sel=" + itoa(id) + ":c:web"} {
		if !strings.Contains(body, want) {
			t.Errorf("jobs view lacks %q", want)
		}
	}
	if strings.Contains(body, "second line") {
		t.Error("only the first error line belongs in the table")
	}
	if _, b, _ := h.get("/automation?view=jobs&f=done"); strings.Contains(b, "Update web on VM") {
		t.Error("the Done filter must hide a failed job")
	}
}

func TestArmedUpdateShowsInSchedulesWithCancel(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://x"})
	at := time.Now().Add(3 * time.Hour)
	j := &jobs.Job{Name: "Update web", Kind: jobs.KindContainer, TargetID: id, Action: "update", Subject: "web", Label: "Update web on VM", State: jobs.Armed,
		When: jobs.When{Mode: jobs.ModeAt, At: at}, Next: at, Created: time.Now()}
	h.st.SaveJob(j)
	_, body, _ := h.get("/automation")
	for _, want := range []string{"Armed for ", " (in ", "Update web on VM", `action="/jobs/` + itoa(j.ID) + `/cancel"`} {
		if !strings.Contains(body, want) {
			t.Errorf("schedules view lacks %q", want)
		}
	}
	tok := h.csrf("/automation")
	if c, _, to := h.post("/jobs/"+itoa(j.ID)+"/cancel", url.Values{"csrf": {tok}, "next": {"/automation"}}); c != 303 || !strings.HasPrefix(to, "/automation") {
		t.Fatalf("cancel: %d %q", c, to)
	}
	if got, _ := h.st.Job(j.ID); got.State != jobs.Cancelled {
		t.Fatalf("state %s", got.State)
	}
}

func TestHoldTimeSettingIsTheDefaultForArming(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	h.st.SetSetting("hold_days", "3")
	if _, body, _ := h.get("/automation"); !strings.Contains(body, `name="valid_days" value="3"`) && !strings.Contains(body, "for 3 days by default") {
		t.Error("the default hold time must come from the setting")
	}
	if _, body, _ := h.get("/automation"); !strings.Contains(body, "for 3 days by default") {
		t.Error("the explanation must state the configured hold time")
	}
}
