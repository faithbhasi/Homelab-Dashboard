package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

func TestAutomationTabs(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	for _, p := range []string{"/automation", "/automation?view=scripts", "/automation?view=jobs", "/automation?view=updates", "/automation?view=schedules", "/automation?view=bogus"} {
		_, body, _ := h.get(p)
		at := -1
		for _, want := range []string{">Updates</a>", ">Armed &amp; schedules</a>", ">Jobs</a>", ">Scripts</a>"} {
			i := strings.Index(body, want)
			if i <= at {
				t.Errorf("%s: %q is missing or out of order", p, want)
			}
			at = i
		}
		for _, gone := range []string{"Saved views", "memory only", "How this works"} {
			if strings.Contains(body, gone) {
				t.Errorf("%s still shows %q", p, gone)
			}
		}
		if main := body[strings.Index(body, "<main"):]; strings.Contains(main, `type="search"`) || strings.Contains(main, "msg bad") {
			t.Errorf("%s shows a search box or a red box", p)
		}
	}
	if c, _, to := h.get("/jobs"); c != 303 || to != "/automation?view=jobs" {
		t.Errorf("/jobs redirects to the Jobs view: %d %q", c, to)
	}
}

func TestUpdatesListsEverythingAndOneFilter(t *testing.T) {
	e := newWhenEnv(t, "manual", flowCfg)
	e.h.st.SaveResult(e.id, checks.Result{Checked: time.Now(), Pending: []string{"web: newer image"}, FoundAll: true,
		Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}, {Name: "db", Type: "container", Status: "running"}}})
	nas, _ := e.h.st.CreateTarget("NAS", "truenas", map[string]string{"host": "10.0.0.2"})
	e.h.st.SaveResult(nas, checks.Result{Checked: time.Now()})
	e.h.st.SaveJob(&jobs.Job{Name: "Update db", Kind: jobs.KindContainer, TargetID: e.id, Action: "update", Subject: "db", Label: "Update db", State: jobs.Failed, LastRun: time.Now(), LastMsg: "no"})
	id := itoa(e.id)
	_, page, _ := e.h.get("/automation")
	has(t, page, `data-key="`+id+`"`, `data-key="`+id+`:c:web"`, `data-key="`+id+`:c:db"`, `data-key="`+itoa(nas)+`"`, "Last update failed", ">Retry</a>", `href="/updates/start?sel=`+id+`:c:web">Update</a>`, "disabled>Update</button>", ">All 4</a>", ">Pending 1</a>", ">Failed 1</a>")
	_, page, _ = e.h.get("/automation?f=pending")
	if strings.Contains(page, `:c:db"`) || !strings.Contains(page, `:c:web"`) || strings.Contains(page, `data-key="`+id+`"`) {
		t.Error("Pending must show only what waits, and a container's update only on its own row")
	}
	rows, _ := e.h.srv.updateRows("all")
	for _, r := range rows {
		if r.Sel == id && (r.Pending != 0 || r.UpdKind != "current") {
			t.Errorf("the host repeats its container's update: %d %s", r.Pending, r.UpdKind)
		}
	}
	e.h.st.SaveResult(e.id, checks.Result{Checked: time.Now(), Pending: []string{"web: newer image, a security fix", "openssl 1 -> 2"},
		Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}, {Name: "db", Type: "container", Status: "running"}}})
	rows, _ = e.h.srv.updateRows("pending")
	for _, r := range rows {
		if r.Sel == id && (r.Pending != 1 || len(r.HUpd.Items) != 1 || r.HUpd.Items[0] != "openssl 1 -> 2" || r.Href != "/updates/start?sel="+id) {
			t.Errorf("the host's own update: %+v %s", r.HUpd, r.Href)
		}
	}
	if len(rows) != 2 {
		t.Errorf("%d rows wait, want the host and web", len(rows))
	}
	_, page, _ = e.h.get("/automation?f=failed")
	if !strings.Contains(page, `:c:db"`) || strings.Contains(page, `:c:web"`) {
		t.Error("Failed must show only what failed")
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
