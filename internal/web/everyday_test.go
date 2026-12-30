package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
)

// The button in the update dialog ends where it says: the container is allowed and in the update. The dialog cannot show
// another page, so one press has to do it.
func TestAllowLighthouseToUpdateItPutsItInTheUpdate(t *testing.T) {
	h, id, tok := selectionHarness(t)
	_, _, to := h.post("/updates/pending", url.Values{"csrf": {tok}, "next": {"/systems?q=a"}})
	_, page, _ := h.get(to)
	form := regexp.MustCompile(`(?s)<form method="post" action="/systems/\d+/policy".*?</form>`).FindString(page)
	f := url.Values{}
	for _, m := range regexp.MustCompile(`name="([^"]+)" value="([^"]*)"`).FindAllStringSubmatch(form, -1) {
		f.Add(m[1], strings.ReplaceAll(m[2], "&amp;", "&"))
	}
	c, _, to := h.post("/systems/"+itoa(id)+"/policy", f)
	if c != 303 {
		t.Fatalf("the button answered with %d and not with the update", c)
	}
	_, _, to = h.get(to)
	path, _, _ := strings.Cut(to, "?")
	if js := batchOf(t, h, path); count(js, jobs.KindContainer) != 3 {
		t.Fatalf("db is not in the update: %d jobs", len(js))
	}
	if p := h.st.ContainerPolicy(id, "db", "postgres:16"); p != jobs.PolicyManual {
		t.Errorf("allowed means only when somebody presses Update now, got %s", p)
	}
	if _, page, _ = h.get(to); strings.Contains(page, "switched off for this container") || !strings.Contains(page, `href="/systems?q=a"`) {
		t.Error("still left out, or the way back is lost")
	}
}

func TestNextCheckFollowsEachSystemsOwnInterval(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	now := time.Now()
	h.st.SetSetting("scan_time", now.Add(6*time.Hour).Format("15:04"))
	add := func(name, every string, ago time.Duration) {
		id, _ := h.st.CreateTarget(name, "linux", map[string]string{"addr": "192.0.2.7", "poll_every": every})
		h.st.SaveResult(id, checks.Result{Checked: now.Add(-ago)})
	}
	add("nightly", "", time.Hour)
	next := func() time.Time {
		for _, r := range h.srv.healthRows() {
			if r.Label == "Next check" {
				at, _ := time.ParseInLocation("Mon 15:04", r.Value, time.Local)
				return at
			}
		}
		return time.Time{}
	}
	if got := next().Format("15:04"); got != now.Add(6*time.Hour).Format("15:04") {
		t.Fatalf("nightly only: %s", got)
	}
	add("hourly", "60", 20*time.Minute)
	want := now.Add(40 * time.Minute).Format("15:04")
	if got := next().Format("15:04"); got != want {
		t.Errorf("health widget says %s, want %s", got, want)
	}
	cs, _ := h.srv.cards()
	for _, g := range h.srv.buildSystems(cs, nil) {
		w := map[string]string{"hourly": want, "nightly": now.Add(6 * time.Hour).Format("15:04")}[g.Host.Name]
		if b, _ := json.Marshal(g.Host.HState); !strings.Contains(string(b), w) {
			t.Errorf("%s: want %s in %s", g.Host.Name, w, b)
		}
	}
	// one that is overdue is next, never in the past
	add("late", "5", time.Hour)
	if got := next().Format("15:04"); got != now.Format("15:04") && got != time.Now().Format("15:04") {
		t.Errorf("overdue: %s", got)
	}
}

// An old browser tab names an app by its number, so a number is never given to another app.
func TestAnOldTabCannotChangeAnotherApp(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	add := func(n string) {
		h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {n}, "url_new": {"http://192.0.2.1/" + n}})
	}
	add("Old")
	id := itoa(int64(h.srv.loadApps()[0].ID))
	h.post("/apps", url.Values{"csrf": {tok}, "act": {"delete:" + id}})
	add("New")
	h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_" + id: {"Old renamed"}, "url_" + id: {"http://192.0.2.1/old"}})
	if l := h.srv.loadApps(); len(l) != 1 || l[0].Name != "New" {
		t.Fatalf("the old tab changed the new app: %+v", l)
	}
	h.post("/apps", url.Values{"csrf": {tok}, "act": {"delete:" + id}})
	if len(h.srv.loadApps()) != 1 {
		t.Fatal("the old tab deleted the new app")
	}
}

func TestEditingAScriptSaysWhatItsScheduleWillRun(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	id, _ := h.st.SaveScript(0, "Clean", "true")
	p := "/scripts/" + itoa(id)
	f := url.Values{"csrf": {tok}, "name": {"Clean"}, "body": {"false"}}
	if _, b, _ := h.get(p); strings.Contains(b, "from their next run") || strings.Contains(b, "from its next run") {
		t.Error("nothing is scheduled")
	}
	if _, _, to := h.post(p+"/edit", f); !strings.Contains(to, flashCode("script-saved")) {
		t.Errorf("went to %s", to)
	}
	h.st.SaveJob(&jobs.Job{Name: "Nightly clean", Kind: jobs.KindScript, Action: "run", Subject: itoa(id), State: jobs.Armed, When: jobs.When{Mode: jobs.ModeWindow, Days: 1, Start: "03:00"}})
	if _, b, _ := h.get(p); !strings.Contains(b, "Nightly clean") || !strings.Contains(b, "from its next run") {
		t.Error("the form does not name the schedule that will run the new commands")
	}
	_, _, to := h.post(p+"/edit", f)
	if _, b, _ := h.get(to); !strings.Contains(b, "Its schedules run the new commands") {
		t.Error("saving does not say that the schedule changed")
	}
}

type failExec struct{ err error }

func (f failExec) Root(context.Context, string) (string, error) { return "", f.err }
func (failExec) Close() error                                   { return nil }

func TestAFailedRestartIsRecordedAsFailed(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	e.h.askFor()
	e.h.st.SetSetting(restartKey(e.id), "yes")
	e.h.st.SetSetting(bootKey(e.id), "1765594800")
	form := url.Values{"csrf": {e.tok}, "ssh_user": {"root"}, "ssh_password": {"pw"}}
	last := func() string { rows, _ := e.h.st.AuditList(1); return rows[0].Action }
	for name, dial := range map[string]func() (patch.Executor, error){
		"refused command": func() (patch.Executor, error) {
			return failExec{errors.New("sudo: a password is required")}, nil
		},
		"machine is off": func() (patch.Executor, error) { return nil, errors.New("dial tcp: i/o timeout") },
	} {
		e.h.srv.Sched.Dial = func(context.Context, string, ssh.PublicKey, patch.Cred) (patch.Executor, error) { return dial() }
		if c, _, _ := e.h.post("/systems/"+itoa(e.id)+"/power/reboot", form); c != 502 {
			t.Errorf("%s: %d", name, c)
		}
		if got := last(); got != "host-reboot-failed" {
			t.Errorf("%s: recorded as %s", name, got)
		}
		if e.h.st.Setting(restartKey(e.id), "") != "yes" {
			t.Errorf("%s: it still needs its restart", name)
		}
	}
	// the connection ends because the machine goes down: that is a restart
	e.h.srv.Sched.Dial = func(context.Context, string, ssh.PublicKey, patch.Cred) (patch.Executor, error) {
		return failExec{errors.New("EOF")}, nil
	}
	if c, _, _ := e.h.post("/systems/"+itoa(e.id)+"/power/reboot", form); c != 303 || last() != "host-reboot" {
		t.Errorf("%d %s", c, last())
	}
	if v := e.h.st.Setting(bootKey(e.id), ""); v != "" {
		t.Errorf("still up since before the restart: %q", v)
	}
}

// Proxmox accepts an action first and does it after that, so a refusal can come a moment later.
func TestAGuestRestartThatProxmoxGivesUpIsFailed(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	h.askFor()
	status := `{"data":{"status":"stopped","exitstatus":"VM is locked (backup)"}}`
	up := true
	pve := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !up:
			panic(http.ErrAbortHandler)
		case r.Method == "POST":
			w.Write([]byte(`{"data":"UPID:pve1:0001:qmreboot:100:x:"}`))
		case strings.Contains(r.URL.Path, "/tasks/"):
			w.Write([]byte(status))
		default:
			w.Write([]byte(`{"data":[{"type":"qemu","name":"web","node":"pve1","vmid":100,"status":"running"}]}`))
		}
	}))
	defer pve.Close()
	id, _ := h.st.CreateTarget("Rack", "proxmox", map[string]string{"url": pve.URL, "node": "pve1", "token_id": "ro@pve!mon", "control": "1"})
	tg, _ := h.st.Target(id)
	h.st.SetTargetSecret(id, h.box.Seal([]byte("read only token"), tg.AAD()))
	f := url.Values{"csrf": {h.csrf("/systems")}, "password": {goodPW}, "code": {auth.TOTP(sec, time.Now().Unix(), 6)}, "token_id": {"a@pve!p"}, "token_secret": {"typed"}}
	p := "/guests/" + itoa(id) + "/pve1/qemu/100/reboot"
	if c, b, _ := h.post(p, f); c != 502 || !strings.Contains(b, "VM is locked") || !strings.Contains(h.auditLog(), "guest-reboot-failed") {
		t.Errorf("recorded as done: %d", c)
	}
	status = `{"data":{"status":"stopped","exitstatus":"OK"}}`
	if c, _, _ := h.post(p, f); c != 303 {
		t.Errorf("a good restart: %d", c)
	}
	up = false
	if c, b, _ := h.post(p, f); c != 502 || strings.Contains(b, "was not found") || !strings.Contains(b, "Rack does not answer") {
		t.Errorf("a machine that is down must be called down: %d", c)
	}
}

func TestADockerHostThatIsDownIsNotAMissingContainer(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	h.askFor()
	id, _ := h.st.CreateTarget("Docker VM", "docker", map[string]string{"url": "http://127.0.0.1:1", "control": "1"})
	c, b, _ := h.post("/containers/"+itoa(id)+"/"+strings.Repeat("a", 64)+"/restart", url.Values{"csrf": {h.csrf("/systems")}})
	if c != 502 || strings.Contains(b, "was not found") || !strings.Contains(b, "Docker VM does not answer") {
		t.Errorf("%d", c)
	}
}

// Home Assistant and TrueNAS are watched through their own API, so Lighthouse cannot restart the machine over SSH.
func TestNoRestartButtonWhereItCannotWork(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	for kind, can := range map[string]bool{"homeassistant": false, "truenas": false, "linux": true, "proxmox": true, "docker": true} {
		id, _ := h.st.CreateTarget(kind, kind, map[string]string{"url": "http://127.0.0.1:1", "addr": "192.0.2.7", "host": "192.0.2.7", "node": "pve1"})
		p := "/systems/" + itoa(id) + "/power/reboot"
		_, b, _ := h.get("/systems")
		if strings.Contains(b, `href="`+p+`"`) != can {
			t.Errorf("%s: button shown is %v", kind, !can)
		}
		if c, _, _ := h.get(p); (c == 200) != can {
			t.Errorf("%s: page %d", kind, c)
		}
	}
}

func TestAlertsForInterruptedAndAutomaticUpdates(t *testing.T) {
	h := newHarness(t)
	for _, k := range []string{"autorun", "autook", "run", "runok"} {
		h.st.SetSetting(runner.AlertKey(k), "0")
	}
	save := func(name string, st jobs.State, by string) {
		h.st.SaveJob(&jobs.Job{Name: name, Label: name, Kind: jobs.KindContainer, Action: "update", Actor: "admin", State: st, Params: map[string]string{"by": by}, When: jobs.When{Mode: jobs.ModeNow}})
	}
	save("Mine", jobs.Running, "")
	save("Nightly", jobs.Running, "schedule")
	h.srv.Sched.Engine.Recover()
	has(t, alertsSent(h), "Failed: Mine", "Failed: Nightly", "restarted while this was running")

	// each box covers its own kind, also for one that was skipped
	h.st.SetSetting(runner.AlertKey("autofail"), "0")
	save("Mine again", jobs.Running, "")
	save("Nightly again", jobs.Running, "schedule")
	h.st.SaveJob(&jobs.Job{Name: "Mine waits", Label: "Mine waits", Kind: jobs.KindContainer, Action: "update", Actor: "admin", State: jobs.Armed, Batch: "b", Params: map[string]string{}, When: jobs.When{Mode: jobs.ModeNow}})
	h.srv.Sched.Engine.Recover()
	got := alertsSent(h)
	has(t, got, "Mine again", "Mine waits")
	if strings.Contains(got, "Nightly again") {
		t.Error("an automatic update came under Your update")
	}
}

// The scheduled update of a machine runs by itself, so it falls under An automatic update.
func TestAScheduledMachineUpdateIsAnAutomaticOne(t *testing.T) {
	h := newHarness(t)
	id, _ := h.st.CreateTarget("Box", "linux", map[string]string{"addr": "192.0.2.7", "mode": "scheduled", "win_on": "1", "win_os": "1", "win_days": "127", "win_start": "03:00"})
	tg, _ := h.st.Target(id)
	if err := h.srv.Sched.SyncWindow(context.Background(), tg, "admin"); err != nil {
		t.Fatal(err)
	}
	js, _ := h.st.ActiveJobs()
	if len(js) != 1 || js[0].Kind != jobs.KindOS || js[0].P("by") != "schedule" {
		t.Fatalf("%d jobs, by %q", len(js), js[0].P("by"))
	}
}

// The same for widgets: a tab that still shows a removed one cannot change the next one.
func TestAnOldTabCannotChangeAnotherWidget(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	ids := func() (top int) {
		for _, w := range h.srv.loadWidgets() {
			top = max(top, w.ID)
		}
		return
	}
	add := func() { h.post("/board/add", url.Values{"csrf": {tok}, "type": {"apps"}}) }
	add()
	old, n := ids(), len(h.srv.loadWidgets())
	h.post("/board/widget/"+itoa(int64(old))+"/remove", url.Values{"csrf": {tok}})
	if len(h.srv.loadWidgets()) != n-1 {
		t.Fatal("not removed")
	}
	add()
	if len(h.srv.loadWidgets()) != n || ids() <= old {
		t.Errorf("number %d was given again: %d", old, ids())
	}
}
