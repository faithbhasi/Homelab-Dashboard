package web

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

var flowCfg = map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey, "control": "1"}

// flow posts the Where and When steps and returns the page with the rest of the steps.
func (e *whenEnv) flow(t *testing.T, want int, v url.Values) string {
	t.Helper()
	v.Set("csrf", e.tok)
	c, page, _ := e.h.post("/automation/new", v)
	if c != want {
		t.Fatalf("the steps answered %d, want %d: %s", c, want, page[max(0, strings.Index(page, "<main")):][:600])
	}
	return page
}

func has(t *testing.T, page string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(page, w) {
			t.Errorf("the page lacks %q", w)
		}
	}
}

func TestNewIsADropDownOfThreeFlows(t *testing.T) {
	e := newWhenEnv(t, "manual", flowCfg)
	_, page, _ := e.h.get("/automation")
	has(t, page, `href="/automation/new?what=update">Update</a>`, `href="/automation/new?what=power">Restart / start / stop</a>`, `href="/automation/new?what=script">Run a script</a>`)
	e.h.st.SaveResult(e.id, checks.Result{Checked: time.Now(), Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}}})
	_, page, _ = e.h.get("/automation/new?what=update")
	has(t, page, `name="sel" value="`+itoa(e.id)+`:c:web"`, `name="repeat" value="monthly"`)
	_, page, _ = e.h.get("/automation/new?what=power")
	has(t, page, `value="d|`+itoa(e.id)+`|web"`, `value="restart"`)
	_, page, _ = e.h.get("/automation/new?what=script")
	has(t, page, `href="/scripts/new?flow=1"`)
}

func TestNewUpdateNowShowsTheLoginOnlyWhenNoneIsSavedAndEndsInTheLog(t *testing.T) {
	e := newWhenEnv(t, "manual", flowCfg)
	id := itoa(e.id)
	e.flow(t, 400, url.Values{"what": {"update"}, "repeat": {"now"}}) // nothing picked
	page := e.flow(t, 200, url.Values{"what": {"update"}, "sel": {id + ":c:web"}, "repeat": {"now"}})
	has(t, page, "Update web on VM now.", "Show commands", `name="ssh_user_`+id+`" value="lighthouse"`, `name="remember"`)
	m := regexp.MustCompile(`action="(/updates/[0-9a-f]+/run)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("the last step must confirm the update that was shown")
	}
	c, _, to := e.h.post(m[1], url.Values{"csrf": {e.tok}, "repeat": {"now"}, "ssh_user_" + id: {"faith"}, "ssh_password_" + id: {"pw"}, "remember": {"1"}})
	if c != 303 || to+"/run" != m[1] {
		t.Fatalf("run: %d %q", c, to)
	}
	if e.h.srv.storedUser(e.id) != "faith" {
		t.Error("Save this login did not save it")
	}
	page = e.flow(t, 200, url.Values{"what": {"update"}, "sel": {id + ":c:web"}, "repeat": {"now"}})
	if strings.Contains(page, `name="ssh_password_`) {
		t.Error("a saved login fits, so the Login step must be gone")
	}
	has(t, page, "faith")
}

func TestARepeatingUpdateOffersToSaveTheLogin(t *testing.T) {
	e := newWhenEnv(t, "manual", flowCfg)
	id := itoa(e.id)
	v := url.Values{"what": {"update"}, "sel": {id + ":c:web"}, "repeat": {"monthly"}, "month_day": {"31"}, "time": {"03:00"}}
	page := e.flow(t, 200, v)
	has(t, page, "on day 31 of every month, or its last day, at 03:00", `<input type="hidden" name="remember" value="1">`)
	if !regexp.MustCompile(`Next runs: \w{3} \d+ \w{3}, \w{3} \d+ \w{3}, \w{3} \d+ \w{3}<`).MatchString(page) {
		t.Error("the review must show the next three dates")
	}
	run := regexp.MustCompile(`action="(/updates/[0-9a-f]+/run)"`).FindStringSubmatch(page)[1]
	v.Set("remember", "1")
	v.Set("ssh_user_"+id, "faith")
	v.Set("ssh_password_"+id, "pw")
	if c, page, _ := e.h.post(run, v); c != 303 {
		t.Fatalf("save: %d %s", c, page)
	}
	js, _ := e.h.st.ActiveJobs()
	if len(js) != 1 || js[0].When.MonthDay != 31 || js[0].State != jobs.Armed || js[0].Next.IsZero() {
		t.Fatalf("jobs: %+v", js)
	}
	_, page, _ = e.h.get("/automation?view=schedules")
	has(t, page, "On day 31 of every month")
}

func TestPowerRunsNowOrOnEveryKindOfSchedule(t *testing.T) {
	e := newWhenEnv(t, "manual", flowCfg)
	sub := "d|" + itoa(e.id) + "|web"
	base := func(kv ...string) url.Values {
		v := url.Values{"what": {"power"}, "subject": {sub}, "action": {"start"}, "csrf": {e.tok}, "time": {"03:00"}}
		for i := 0; i < len(kv); i += 2 {
			v[kv[i]] = append(v[kv[i]], kv[i+1])
		}
		return v
	}
	page := e.flow(t, 200, base("repeat", "weekly", "day", "0"))
	has(t, page, "Start web on VM every Sunday at 03:00.", "docker start web", `action="/schedules"`, "Next runs")
	if strings.Contains(page, "ssh_password") || strings.Contains(page, "token_secret") {
		t.Error("a container needs no login")
	}
	tomorrow := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	for name, v := range map[string]url.Values{"weekly": base("repeat", "weekly", "day", "0"), "daily": base("repeat", "daily"), "monthly": base("repeat", "monthly", "month_day", "31"), "once": base("repeat", "once", "date", tomorrow)} {
		if c, page, _ := e.h.post("/schedules", v); c != 303 {
			t.Fatalf("%s: %d %s", name, c, page)
		}
	}
	ts, _ := e.h.st.Tasks()
	if len(ts) != 4 {
		t.Fatalf("%d schedules", len(ts))
	}
	for _, v := range []url.Values{base("repeat", "weekly"), base("repeat", "monthly"), base("repeat", "once", "date", "2020-01-01"), base("repeat", "daily", "time", "25:99", "x", ""), base("repeat", "never")} {
		if v.Get("repeat") == "daily" {
			v.Set("time", "25:99")
		}
		if c, _, _ := e.h.post("/schedules", v); c != 400 {
			t.Errorf("%v was accepted: %d", v, c)
		}
	}
	c, _, to := e.h.post("/schedules", base("repeat", "now"))
	if c != 303 || !strings.HasPrefix(to, "/updates/") {
		t.Fatalf("now: %d %q", c, to)
	}
	for i := 0; i < 100; i++ {
		if _, page, _ = e.h.get(to); strings.Contains(page, "already running") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	has(t, page, "already running, nothing to do")
}

func TestAScriptUsesTheSavedLoginAndShowsItsOutputInTheLog(t *testing.T) {
	e := newWhenEnv(t, "manual", flowCfg)
	id, _ := e.h.st.CreateTarget("Web-VM", "linux", map[string]string{"addr": "10.0.0.9", "patch_addr": "10.0.0.9", "patch_host_key": updHostKey, "mode": "manual"})
	e.h.st.SetPatchEnabled(id, true)
	sid, _ := e.h.st.SaveScript(0, "Clean logs", "journalctl --vacuum-time=14d")
	e.reply = func(string) string { return "Vacuuming done\n" }
	v := url.Values{"what": {"script"}, "script": {itoa(sid)}, "system": {itoa(id)}, "repeat": {"now"}}
	page := e.flow(t, 200, v)
	has(t, page, "Run Clean logs on Web-VM now.", "journalctl --vacuum-time=14d", `name="ssh_password"`)
	v.Set("ssh_user", "faith")
	v.Set("ssh_password", "a typed password")
	v.Set("remember", "1")
	c, _, to := e.h.post("/schedules", v)
	if c != 303 || !strings.HasPrefix(to, "/updates/") {
		t.Fatalf("run: %d %q", c, to)
	}
	for i := 0; i < 100; i++ {
		if _, page, _ = e.h.get(to); strings.Contains(page, "Vacuuming done") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	has(t, page, "Vacuuming done")
	if strings.Contains(page, "a typed password") {
		t.Error("the password is in the log")
	}
	if e.h.srv.storedUser(id) != "faith" {
		t.Error("the login was not saved")
	}
	if page = e.flow(t, 200, v); strings.Contains(page, `name="ssh_password"`) {
		t.Error("the Login step must be gone once a login is saved")
	}
	v.Del("ssh_password")
	v.Set("repeat", "daily")
	v.Set("time", "03:00")
	if c, page, _ := e.h.post("/schedules", v); c != 303 {
		t.Fatalf("a schedule with the saved login: %d %s", c, page)
	}
}

func TestTheConfirmStepFollowsTheSwitches(t *testing.T) {
	e := newWhenEnv(t, "manual", flowCfg)
	v := url.Values{"what": {"power"}, "subject": {"d|" + itoa(e.id) + "|web"}, "action": {"start"}, "repeat": {"daily"}, "time": {"03:00"}}
	if page := e.flow(t, 200, v); strings.Contains(page, "lh_code") {
		t.Error("the switch is off, so no code may be asked")
	}
	e.h.askFor(askSchedule)
	has(t, e.flow(t, 200, v), "lh_code")
	if c, _, _ := e.h.post("/schedules", v); c != 401 {
		t.Errorf("the server must enforce the switch: %d", c)
	}
}

func TestTheNextRunsAreToldWhilePicking(t *testing.T) {
	e := newWhenEnv(t, "manual", flowCfg)
	_, body, _ := e.h.get("/automation/when?repeat=monthly&month_day=31&time=03:00")
	has(t, body, "day 31 of every month")
	if strings.Count(body, ",") < 2 {
		t.Errorf("three dates expected: %s", body)
	}
	if _, body, _ = e.h.get("/automation/when?repeat=weekly&time=03:00"); !strings.Contains(body, "day") {
		t.Errorf("say what is missing: %s", body)
	}
}
