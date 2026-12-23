package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// askFor turns every switch off except the ones named.
func (h *harness) askFor(on ...string) {
	for _, a := range secActions {
		h.st.SetSetting(askKey(a.Key), "0")
	}
	for _, k := range on {
		h.st.SetSetting(askKey(k), "1")
	}
}

// askAll turns every switch on.
func (h *harness) askAll() {
	for _, a := range secActions {
		h.st.SetSetting(askKey(a.Key), "1")
	}
}

func TestDefaultsAskOnlyForSignInAndPower(t *testing.T) {
	h := newHarness(t)
	want := map[string]bool{askSignIn: true, askPower: true, askUpdate: false, askArm: false, askSchedule: false, askScript: false, askSaveLogin: false}
	if len(secActions) != len(want) {
		t.Fatalf("%d switches, want %d", len(secActions), len(want))
	}
	for k, v := range want {
		if h.srv.asks(k) != v {
			t.Errorf("%s: asks = %v, want %v", k, !v, v)
		}
	}
}

// Every action is posted without a password: with only its own switch on it must answer 401, and with
// every switch off the answer must be anything but 401. The audit log and the form check stay either way.
func TestEachSwitchIsEnforcedByTheServer(t *testing.T) {
	h := newHarness(t)
	h.login()
	tok := h.csrf("/")
	dock, _ := h.st.CreateTarget("Docker-VM", "docker", map[string]string{"url": "http://127.0.0.1:1", "control": "1", "patch_addr": "127.0.0.1:1", "patch_host_key": updHostKey})
	h.st.SetPatchEnabled(dock, true)
	pve, _ := h.st.CreateTarget("Proxmox", "proxmox", map[string]string{"url": "https://127.0.0.1:1", "control": "1"})
	sc, err := h.st.SaveScript(0, "Tidy", "true")
	if err != nil {
		t.Fatal(err)
	}
	mk := func(kind, subject, action string) string {
		id, err := h.st.CreateTask(&store.Task{Name: kind + action, Kind: kind, TargetID: dock, Subject: subject, Action: action, Label: action, When: jobs.When{Mode: jobs.ModeWindow, Days: 127, Start: "03:00"}, Next: time.Now().Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return "/schedules/" + itoa(id)
	}
	restart, start := mk("docker", ctrID, "restart"), mk("docker", ctrID, "start")
	run := mk("script", itoa(sc), "run")
	roll := &jobs.Job{Name: "Update web", Kind: jobs.KindContainer, TargetID: dock, Action: "update", Subject: "web", Label: "web", Trust: jobs.TrustManual, State: jobs.Done, When: jobs.When{Mode: jobs.ModeNow}, Params: map[string]string{"prev_image": "x"}}
	h.st.SaveJob(roll)
	login := url.Values{"ssh_user": {"admin"}, "ssh_password": {"pw"}}
	d, p, s := itoa(dock), itoa(pve), itoa(sc)
	for _, c := range []struct {
		path string
		form url.Values
		asks []string
	}{
		{"/jobs/" + itoa(roll.ID) + "/rollback", login, []string{askUpdate}},
		{"/systems/" + d + "/policy", url.Values{"item": {"c:web"}, "policy": {"auto"}, "confirm": {"1"}}, []string{askSchedule}},
		{"/schedules", url.Values{"name": {"R"}, "repeat": {"weekly"}, "time": {"03:00"}, "day": {"1"}, "subject": {"d|" + d + "|" + ctrID}, "action": {"restart"}}, []string{askSchedule, askPower}},
		{"/schedules", url.Values{"name": {"S"}, "repeat": {"weekly"}, "time": {"03:00"}, "day": {"1"}, "subject": {"d|" + d + "|" + ctrID}, "action": {"start"}}, []string{askSchedule}},
		{"/schedules", url.Values{"name": {"X"}, "repeat": {"weekly"}, "time": {"03:00"}, "day": {"1"}, "subject": {"s|" + s + "|" + d}, "action": {"run"}}, []string{askSchedule, askScript}},
		{restart + "/resume", nil, []string{askSchedule, askPower}},
		{start + "/resume", nil, []string{askSchedule}},
		{run + "/arm", login, []string{askSchedule, askScript}},
		{restart + "/run", nil, []string{askPower}},
		{run + "/run", nil, []string{askScript}},
		{"/scripts", url.Values{"name": {"New"}, "body": {"true"}}, []string{askScript}},
		{"/scripts/" + s + "/edit", url.Values{"name": {"Tidy"}, "body": {"false"}}, []string{askScript, askSchedule}},
		{"/schedules", url.Values{"script": {s}, "repeat": {"now"}, "system": {d}, "ssh_user": {"admin"}, "ssh_password": {"pw"}}, []string{askScript}},
		{"/schedules/storage", url.Values{"store": {"on"}}, []string{askSaveLogin}},
		{"/systems/" + d + "/login", login, []string{askSaveLogin}},
		{"/settings", url.Values{"action": {"registryadd"}, "host": {"ghcr.io"}, "reg_user": {"u"}, "reg_secret": {"t"}}, []string{askSaveLogin}},
		{"/containers/" + d + "/" + ctrID + "/stop", nil, []string{askPower}},
		{"/containers/" + d + "/" + ctrID + "/start", nil, nil},
		{"/guests/" + p + "/pve/qemu/100/reboot", url.Values{"token_id": {"a"}, "token_secret": {"b"}}, []string{askPower}},
		{"/systems/" + d + "/power/reboot", login, []string{askPower}},
	} {
		form := url.Values{"csrf": {tok}}
		for k, v := range c.form {
			form[k] = v
		}
		needs := map[string]bool{}
		for _, a := range c.asks {
			needs[a] = true
		}
		// denied answers first: those change nothing
		for _, pass := range []bool{true, false} {
			for _, a := range secActions {
				if a.Key == askSignIn || needs[a.Key] != pass {
					continue
				}
				h.srv.byUser.Reset("ctl:admin")
				h.srv.byIP.Reset("127.0.0.1")
				h.askFor(a.Key)
				if code, _, _ := h.post(c.path, form); (code == 401) != pass {
					t.Errorf("%s %v with only %q on: %d, want a refusal: %v", c.path, c.form["action"], a.Key, code, pass)
				}
			}
		}
	}
	// with everything off the form check still applies
	h.askFor()
	if code, _, _ := h.post("/schedules", url.Values{"name": {"R"}}); code != 403 {
		t.Errorf("no CSRF token: %d", code)
	}
}

func TestActionsStayRateLimitedWithEverySwitchOff(t *testing.T) {
	h := newHarness(t)
	h.login()
	tok := h.csrf("/")
	h.askFor()
	id, _ := h.st.SaveScript(0, "Tidy", "true")
	vm, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy"})
	tid, err := h.st.CreateTask(&store.Task{Name: "x", Kind: "script", TargetID: vm, Subject: itoa(id), Action: "run", Label: "x", When: jobs.When{Mode: jobs.ModeWindow, Days: 1, Start: "03:00"}})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		h.srv.acts.Fail("act:admin")
	}
	for _, p := range []string{"/schedules/" + itoa(tid) + "/pause", "/schedules/" + itoa(tid) + "/delete", "/scripts/" + itoa(id) + "/delete", "/settings/summary-token/revoke", "/alerts", "/scan", "/scan/" + itoa(vm), "/start/test/" + itoa(vm)} {
		if c, _, _ := h.post(p, url.Values{"csrf": {tok}}); c != 429 {
			t.Errorf("%s: %d, want 429", p, c)
		}
	}
	if _, err := h.st.Script(id); err != nil {
		t.Error("the script must still be there")
	}
}

func TestLooseningASwitchAsksForPasswordAndCode(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	tok := h.csrf("/settings")
	save := func(v url.Values) (int, string) {
		c, b, _ := h.post("/settings", v)
		return c, b
	}
	on := func(keys ...string) url.Values {
		v := url.Values{"csrf": {tok}, "action": {"codes"}}
		for _, k := range keys {
			v.Set("ask_"+k, "1")
		}
		return v
	}
	// stricter: no code needed
	if c, _ := save(on(askSignIn, askPower, askUpdate)); c != 303 || !h.srv.asks(askUpdate) {
		t.Fatalf("turning a switch on: %d", c)
	}
	// looser: refused without a code, and nothing changes, not even a switch turned on in the same form
	if c, _ := save(on(askSignIn, askUpdate, askArm)); c != 401 || !h.srv.asks(askPower) || h.srv.asks(askArm) {
		t.Fatalf("turning power off without a code: %d", c)
	}
	if c, _ := save(h.stepVals(sec, tok, 30, on(askSignIn, askUpdate, askArm))); c != 303 || h.srv.asks(askPower) || !h.srv.asks(askArm) {
		t.Fatalf("turning power off with a code: %d", c)
	}
	// the sign-in code also needs the risk accepted
	if c, b := save(h.stepVals(sec, tok, 30, on(askUpdate, askArm))); c != 400 || !strings.Contains(b, "Anyone who learns your password") || !h.srv.asks(askSignIn) {
		t.Fatalf("sign-in code off without accepting the risk: %d", c)
	}
	v := h.stepVals(sec, tok, 30, on(askUpdate, askArm))
	v.Set("risk", "1")
	if c, _ := save(v); c != 303 || h.srv.asks(askSignIn) {
		t.Fatalf("sign-in code off: %d", c)
	}
	if _, b, _ := h.get("/settings/security"); !strings.Contains(b, "Sign-in code is off") {
		t.Error("the tab must say that the sign-in code is off")
	}
	if a := h.auditLog(); !strings.Contains(a, "security-switches") {
		t.Error("the change must be in the audit log")
	}
}

func TestStoringALoginLeavesTheUpdateSwitchAlone(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.askFor()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy", "patch_addr": "127.0.0.1", "patch_host_key": updHostKey})
	if c, _, _ := h.post("/systems/"+itoa(id)+"/login", url.Values{"csrf": {h.csrf("/")}, "ssh_user": {"admin"}, "ssh_password": {"pw"}}); c != 303 {
		t.Fatalf("store: %d", c)
	}
	if h.srv.asks(askUpdate) {
		t.Error("a saved login must not turn the switch on")
	}
}

func TestSignInWithoutCodeWhenItsSwitchIsOff(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.post("/logout", url.Values{"csrf": {h.csrf("/")}})
	h.askFor()
	c, _, loc := h.post("/login", url.Values{"username": {"admin"}, "password": {goodPW}})
	if c != 303 || loc != "/" {
		t.Fatalf("password only: %d %q", c, loc)
	}
	if c, _, _ := h.get("/systems"); c != 200 {
		t.Fatalf("not signed in: %d", c)
	}
}

func TestOlderActionsAreRateLimitedToo(t *testing.T) {
	h := newHarness(t)
	h.login()
	tok := h.csrf("/systems")
	id, _ := h.st.CreateTarget("nas1", "truenas", map[string]string{"host": "10.0.0.2"})
	for i := 0; i < 2000 && h.srv.acts.Allow("act:admin") == nil; i++ {
		h.srv.acts.Fail("act:admin")
	}
	for _, p := range []string{"/credentials/" + itoa(id) + "/test", "/credentials/" + itoa(id) + "/rotate", "/systems/" + itoa(id) + "/delete"} {
		if c, _, _ := h.post(p, url.Values{"csrf": {tok}, "secret": {"x"}, "confirm": {"1"}}); c != 429 {
			t.Errorf("%s: %d", p, c)
		}
	}
}
