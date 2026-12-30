package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// "As soon as one is found": saving it is the opt-in, it is behind the schedule switch, and the next check
// that finds an update arms it without anyone pressing a button.
func TestAnUpdateThatIsFoundIsInstalledWithoutAsking(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.saveLogin(t, "lh")
	e.h.srv.Runner.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		return checks.Result{Checked: time.Now(), Pending: []string{"web: newer image behind nginx:1.27"}}
	}
	page := "/systems/" + itoa(e.id) + "/window"
	form := url.Values{"csrf": {e.tok}, "on": {"1"}, "when": {"found"}, "ctr": {"1"}, "all": {"1"}}
	e.h.askFor(askSchedule)
	if c, _, _ := e.h.post(page, form); c != 401 {
		t.Fatalf("it needs the password and a code: %d", c)
	}
	c, body, _ := e.h.post(page, e.h.stepVals(e.sec, e.tok, 30, form))
	if c != 303 {
		t.Fatalf("%d %.300s", c, body[max(strings.Index(body, `role="alert"`), 0):])
	}
	tg, _ := e.h.st.Target(e.id)
	if tg.Mode() != jobs.TrustScheduled || !sched.WindowOf(tg).Found {
		t.Fatalf("%v", tg.Config)
	}
	// what already waits is picked up at once, not at the next nightly check
	var js []*jobs.Job
	for i := 0; i < 100 && len(js) == 0; i++ {
		time.Sleep(20 * time.Millisecond)
		js, _ = e.h.st.ActiveJobs()
	}
	if len(js) != 1 || js[0].Subject != "web" {
		t.Fatalf("%+v", js)
	}
	for _, p := range []string{"/systems/" + itoa(e.id) + "/details", "/automation?view=schedules"} {
		if _, body, _ := e.h.get(p); !strings.Contains(body, "s soon as one is found") {
			t.Errorf("%s does not say that this system updates itself", p)
		}
	}
	// off again: nothing stays armed, and this never asks
	if c, _, _ := e.h.post(page, url.Values{"csrf": {e.tok}}); c != 303 {
		t.Fatal(c)
	}
	if js, _ := e.h.st.ActiveJobs(); len(js) != 0 {
		t.Fatal("still armed")
	}
}

func TestFoundRefusesWhatCannotWork(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.h.askFor()
	form := url.Values{"csrf": {e.tok}, "on": {"1"}, "when": {"found"}, "ctr": {"1"}}
	if c, b, _ := e.h.post("/systems/"+itoa(e.id)+"/window", form); c != 400 || !strings.Contains(b, "saved login") {
		t.Fatalf("no login: %d", c)
	}
	e.saveLogin(t, "lh")
	form["os"] = []string{"1"}
	if c, b, _ := e.h.post("/systems/"+itoa(e.id)+"/window", form); c != 400 || !strings.Contains(b, "does not install them") {
		t.Fatalf("the packages of a Docker host are never installed by themselves: %d", c)
	}
	id, _ := e.h.st.CreateTarget("box", "linux", pinnedCfg("addr", "10.0.0.7"))
	e.h.srv.Store.SetCred(sched.SSHCredKey(id), e.h.srv.Box.Seal(sched.EncodeCred(patch.Cred{User: "lh", Password: []byte("pw")}), store.CredAAD(sched.SSHCredKey(id))))
	if c, b, _ := e.h.post("/systems/"+itoa(id)+"/window", url.Values{"csrf": {e.tok}, "on": {"1"}, "when": {"found"}, "os": {"1"}}); c != 400 || !strings.Contains(b, "helper") {
		t.Fatalf("no helper: %d", c)
	}
}

func haWeb(t *testing.T) (*harness, int64, *[]string) {
	h := newHarness(t)
	h.login()
	var calls []string
	have := "2026.11.1"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := r.Header.Get("Authorization"); a != "Bearer made-up-update" && a != "Bearer made-up-check" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/":
			w.Write([]byte("{}"))
		case "/api/states":
			st := "on"
			if have == "2026.12.2" {
				st = "off"
			}
			json.NewEncoder(w).Encode([]map[string]any{{"entity_id": "update.home_assistant_core_update", "state": st, "attributes": map[string]any{
				"friendly_name": "Home Assistant Core", "installed_version": have, "latest_version": "2026.12.2", "supported_features": 9}}})
		case "/api/services/update/install":
			calls = append(calls, r.Header.Get("Authorization"))
			have = "2026.12.2"
			w.Write([]byte("[]"))
		}
	}))
	t.Cleanup(srv.Close)
	id, _ := h.st.CreateTarget("Home", "homeassistant", map[string]string{"url": srv.URL, "mode": "manual"})
	tg, _ := h.st.Target(id)
	h.st.SetTargetSecret(id, h.srv.Box.Seal([]byte("made-up-check"), tg.AAD()))
	h.st.SaveResult(id, checks.Result{Checked: time.Now(), Pending: []string{"Home Assistant Core 2026.11.1 -> 2026.12.2"}})
	h.srv.Runner.Check = runner.RunCheck
	h.askFor()
	return h, id, &calls
}

func TestHomeAssistantIsUpdatedWithATokenAndNoSSH(t *testing.T) {
	h, id, calls := haWeb(t)
	tid, tok := itoa(id), h.csrf("/systems")
	_, _, loc := h.get("/updates/start?sel=" + tid)
	if !strings.HasPrefix(loc, "/updates/") {
		t.Fatalf("no preview: %q", loc)
	}
	_, page, _ := h.get(loc)
	if !strings.Contains(page, "Update token") || !strings.Contains(page, "2026.12.2") || strings.Contains(page, "SSH user") || strings.Contains(page, "apt-get") || strings.Contains(page, "SSH password") || strings.Contains(page, "helper script") {
		t.Fatal("the dialog must ask for a token, not for an SSH login")
	}
	run := func(token string) (int, string) {
		c, b, _ := h.post(loc+"/run", url.Values{"csrf": {tok}, "when": {"now"}, "remember": {"1"}, "ssh_user_" + tid: {sched.HATokenUser}, "ssh_password_" + tid: {token}})
		return c, b
	}
	if c, b := run("wrong"); c != 502 || !strings.Contains(b, "did not accept the update token") || strings.Contains(b, "SSH password") {
		t.Fatalf("%d", c)
	}
	if len(*calls) != 0 {
		t.Fatal("nothing may be installed yet")
	}
	if c, b := run("made-up-update"); c != 303 {
		t.Fatalf("%d %.300s", c, b[max(strings.Index(b, `role="alert"`), 0):])
	}
	var j *jobs.Job
	for i := 0; i < 200; i++ {
		js, _ := h.st.JobsInBatch(strings.TrimPrefix(loc, "/updates/"))
		if j = js[0]; j.State.Terminal() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if j.State != jobs.Done || len(*calls) != 1 || (*calls)[0] != "Bearer made-up-update" {
		t.Fatalf("%s %s %v", j.State, j.LastMsg, *calls)
	}
	if h.srv.storedUser(id) == "" {
		t.Fatal("Save this token was ticked")
	}
	for _, p := range []string{"/systems/" + tid + "/credentials", "/systems/" + tid + "/details", "/systems/" + tid + "/updates"} {
		_, page, _ := h.get(p)
		if !strings.Contains(page, "pdate token") || strings.Contains(page, "SSH") || strings.Contains(page, "made-up-") {
			t.Errorf("%s: a token field, no SSH, and no saved value", p)
		}
	}
}

func TestTheUpdateTokenIsSavedAndTestedInThePopup(t *testing.T) {
	h, id, calls := haWeb(t)
	p, tok := "/systems/"+itoa(id)+"/credentials", h.csrf("/systems")
	form := func(action, token string) url.Values {
		return url.Values{"csrf": {tok}, "action": {action}, "ssh_user": {sched.HATokenUser}, "ssh_password": {token}}
	}
	if _, b, _ := h.post(p, form("login-test", "made-up-update")); !strings.Contains(b, "✓ Home") || strings.Contains(b, "✗") {
		t.Fatal("test")
	}
	// the token of the checks may be typed here too, or taken over without typing it; the page never holds it
	if c, _, _ := h.post(p, form("login-save", "made-up-check")); c != 303 || h.srv.storedUser(id) == "" {
		t.Fatal("the check token is accepted as the update token")
	}
	tg, _ := h.st.Target(id)
	h.srv.forgetLogin("admin", tg)
	h.askFor(askSaveLogin)
	if c, _, _ := h.post(p, form("login-same", "")); c != 401 || h.srv.storedUser(id) != "" {
		t.Fatalf("taking it over asks for the password and code like any saved login: %d", c)
	}
	h.askFor()
	if _, b, _ := h.get(p); !strings.Contains(b, `value="login-same"`) || strings.Contains(b, "made-up-") {
		t.Fatal("no button to use the check token")
	}
	if c, _, _ := h.post(p, form("login-same", "")); c != 303 {
		t.Fatalf("use the check token: %d", c)
	}
	if cr, err := h.srv.storedLogin(id); err != nil || cr.User != sched.HATokenUser || string(cr.Password) != "made-up-check" {
		t.Fatal("the check token was not taken over")
	}
	h.st.SetTargetSecret(id, "")
	if c, _, _ := h.post(p, form("login-same", "")); c != 400 {
		t.Fatalf("no check token saved: %d", c)
	}
	h.st.SetTargetSecret(id, h.srv.Box.Seal([]byte("made-up-check"), tg.AAD()))
	if c, _, _ := h.post(p, form("login-save", "made-up-update")); c != 303 || h.srv.storedUser(id) == "" {
		t.Fatal("save")
	}
	if c, b, _ := h.post("/systems/"+itoa(id)+"/window", url.Values{"csrf": {tok}, "on": {"1"}, "when": {"found"}}); c != 303 {
		t.Fatalf("%d %.300s", c, b[max(strings.Index(b, `role="alert"`), 0):])
	}
	for i := 0; i < 200; i++ {
		if js, _ := h.st.ActiveJobs(); len(js) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.srv.Sched.Tick(context.Background())
	if len(*calls) != 1 {
		t.Fatalf("the update that was waiting installs itself: %v", *calls)
	}
}

func TestAWeeklyHomeAssistantUpdateTakesWhatWaitsThen(t *testing.T) {
	h, id, _ := haWeb(t)
	tid, tok := itoa(id), h.csrf("/systems")
	_, _, loc := h.get("/updates/start?sel=" + tid)
	c, b, _ := h.post(loc+"/run", url.Values{"csrf": {tok}, "when": {"later"}, "repeat": {"daily"}, "time": {"04:00"}, "remember": {"1"}, "ssh_user_" + tid: {sched.HATokenUser}, "ssh_password_" + tid: {"made-up-update"}})
	if c != 303 {
		t.Fatalf("%d %.300s", c, b[max(strings.Index(b, `role="alert"`), 0):])
	}
	js, _ := h.st.ActiveJobs()
	if len(js) != 1 || !js[0].When.Recurring() || js[0].P("items") != "" {
		t.Fatalf("it must not keep today's list: %+v", js)
	}
}
