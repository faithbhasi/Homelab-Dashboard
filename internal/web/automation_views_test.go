package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

func TestAutomationHasThreeViewsAndOneNewButton(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	for _, p := range []string{"/automation", "/automation?view=scripts", "/automation?view=jobs", "/automation?view=updates", "/automation?view=list"} {
		_, body, _ := h.get(p)
		for _, want := range []string{">Armed &amp; schedules</a>", "Scripts &amp; patching</a>", ">Jobs</a>", `href="/automation/new"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q", p, want)
			}
		}
		if strings.Count(body, ">+ New</a>") != 1 {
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
	_, body, _ := h.get("/automation?view=schedules")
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

func TestNewFlowWalksWhatWhereWhenReviewConfirmAndCreatesTheSchedule(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey, "control": "1"})
	get := func(q string) string {
		c, b, _ := e.h.get("/automation/new?" + q)
		if c != 200 {
			t.Fatalf("%s: %d", q, c)
		}
		return b
	}
	if b := get(""); !strings.Contains(b, "What do you want to automate") {
		t.Fatal("step 1 missing")
	}
	// asking for a later step before an earlier one is answered goes back to the earlier one
	if b := get("step=when"); !strings.Contains(b, "What do you want to automate") {
		t.Fatal("a later step must send you back to What")
	}
	if b := get("step=when&what=power"); !strings.Contains(b, "Where should it run") {
		t.Fatal("When without Where must send you back to Where")
	}
	where := "d|" + itoa(e.id) + "|web"
	if b := get("step=where&what=power"); !strings.Contains(b, "web") && !strings.Contains(b, "Where should it run") {
		t.Fatal("step 2")
	}
	b := get("step=review&what=power&where=" + url.QueryEscape(where) + "&name=Restart+web&action=restart&day=1&at=03:00")
	if !strings.Contains(b, "Restart container web") || !strings.Contains(b, "<h4>Commands</h4>") || !strings.Contains(b, "docker restart web") {
		t.Fatalf("review step lacks the sentence or the commands: %s", b)
	}
	b = get("step=confirm&what=power&where=" + url.QueryEscape(where) + "&name=Restart+web&action=restart&day=1&at=03:00")
	if !strings.Contains(b, `action="/schedules"`) || !strings.Contains(b, `name="lh_code"`) {
		t.Fatal("the last step must ask for the password and code and post to /schedules")
	}
	// the final post, with the password and code, makes exactly one schedule that carries the proof
	form := url.Values{"csrf": {e.tok}, "name": {"Restart web"}, "subject": {where}, "action": {"restart"}, "at": {"03:00"}, "day": {"1"},
		"lh_password": {goodPW}, "lh_code": {auth.TOTP(e.sec, time.Now().Unix(), 6)}}
	if c, _, _ := e.h.post("/schedules", form); c != 303 {
		t.Fatalf("create: %d", c)
	}
	ts, _ := e.h.st.Tasks()
	if len(ts) != 1 {
		t.Fatalf("tasks: %d", len(ts))
	}
	j, _ := e.h.st.Job(ts[0].ID)
	if !j.HasProof() || j.TargetKind != "container" {
		t.Fatalf("proof %v kind %q", j.HasProof(), j.TargetKind)
	}
}

func TestNewFlowLinksDoNotRepeatTheStep(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey, "control": "1"})
	_, b, _ := e.h.get("/automation/new?step=review&what=power&where=" + url.QueryEscape("d|"+itoa(e.id)+"|web") + "&name=x&action=restart&day=1&at=03:00")
	i := strings.Index(b, "Next: confirm")
	if i < 0 {
		t.Fatal("no confirm link")
	}
	link := b[strings.LastIndex(b[:i], `href="`):i]
	if strings.Count(link, "step=") != 1 || !strings.Contains(link, "step=confirm") {
		t.Fatalf("the link must carry exactly one step: %s", link)
	}
}
