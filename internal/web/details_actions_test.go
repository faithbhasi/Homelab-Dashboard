package web

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
)

// The details popup offers the one update action that fits: Update now when something waits, else a check. A Docker
// host has nothing waiting when only its containers do.
func TestDetailsOfferTheUpdateActionThatFits(t *testing.T) {
	e := newWhenEnv(t, "manual", flowCfg)
	save := func(pending ...string) {
		e.h.st.SaveResult(e.id, checks.Result{Checked: time.Now(), Pending: pending, FoundAll: true,
			Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}, {Name: "db", Type: "container", Status: "running"}}})
	}
	id := itoa(e.id)
	look := func(sel string, update bool) {
		t.Helper()
		_, b, _ := e.h.get("/systems/" + id + "/details?sel=" + sel)
		if got := strings.Contains(b, `href="/updates/start?sel=`+strings.ReplaceAll(sel, ":", "%3a")+`">Update now</a>`); got != update {
			t.Errorf("%s: Update now shown = %v", sel, got)
		}
		if got := strings.Contains(b, ">Check for updates</button>"); got == update {
			t.Errorf("%s: Check for updates shown = %v", sel, got)
		}
	}
	save("web: newer image")
	look(id+":c:web", true)
	look(id+":c:db", false)
	look(id, false)
	for _, g := range e.h.srv.buildSystems(func() []card { c, _ := e.h.srv.cards(); return c }(), nil) {
		if g.Host.Pending != 0 || g.Host.UpdKind != "current" {
			t.Errorf("the host repeats the update of its container: %d %s", g.Host.Pending, g.Host.UpdKind)
		}
	}
	save("web: newer image", "openssl 1 -> 2")
	look(id, true)
}

func TestDetailsStopNextToTheLogo(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"control": "1"})
	id := itoa(e.id)
	_, b, _ := e.h.get("/systems/" + id + "/details?sel=" + id + ":c:web")
	if top, _, _ := strings.Cut(b, `<dl class="facts">`); !strings.Contains(top, "/containers/"+id+"/"+ctrID+"/stop?n=web") {
		t.Error("a running container has no Stop button at the top")
	}
	_, b, _ = e.h.get("/systems/" + id + "/details?sel=" + id) // the machine itself, once a check reached it
	if strings.Contains(b, "/power/shutdown") {
		t.Error("a machine that was never reached offers Stop")
	}
	e.h.st.SaveResult(e.id, checks.Result{Checked: time.Now(), Resources: []checks.Resource{{Name: "docker-proxy", Type: "container", Status: "running"}, {Name: "web", Type: "container", Status: "running"}}})
	_, b, _ = e.h.get("/systems/" + id + "/details?sel=" + id)
	has(t, b, `href="/systems/`+id+`/power/shutdown"`)
	e.h.st.UpdateTarget(e.id, "VM", map[string]string{"url": "http://127.0.0.1:1"})
	_, b, _ = e.h.get("/systems/" + id + "/details?sel=" + id + ":c:web")
	has(t, b, ">Allow start and stop</a>")
}

// The saved login of a machine without the helper cannot update the machine: the dialog says so before it is pressed.
func TestDialogAsksForThePasswordWhenTheSavedLoginIsNotEnough(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.saveLogin(t, "faith")
	_, page, _ := e.h.get(e.preview(t, nil))
	has(t, page, `<details class="needlogin" open>`, "Type the password for this update")
	_, page, _ = e.h.get(e.preview(t, url.Values{"item": {"c:web"}}))
	if strings.Contains(page, `<details class="needlogin" open>`) || strings.Contains(page, "Type the password for this update") {
		t.Error("a container needs no more than the saved login")
	}
}

func TestShortestPasswordIsASetting(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	h.askFor()
	tok := h.csrf("/")
	limit := func(n string) url.Values {
		return url.Values{"csrf": {tok}, "action": {"session"}, "idle_minutes": {"30"}, "session_hours": {"12"}, "password_min": {n}}
	}
	change := func(pw string) url.Values {
		return url.Values{"csrf": {tok}, "action": {"password"}, "new": {pw}, "confirm": {pw}}
	}
	if c, _, _ := h.post("/settings", limit("8")); c != 303 || h.st.Setting("password_min", "") != "8" {
		t.Fatalf("a longer password needs no code: %d", c)
	}
	if c, b, _ := h.post("/settings", change("seven77")); c != 400 || !strings.Contains(b, "at least 8 characters") {
		t.Errorf("7 of 8: %d", c)
	}
	if c, _, _ := h.post("/settings", limit("4")); c != 401 || h.st.Setting("password_min", "") != "8" {
		t.Errorf("a shorter one is less strict, so it needs a code: %d", c)
	}
	for _, n := range []string{"0", "65", "x"} {
		if c, _, _ := h.post("/settings", limit(n)); c != 400 {
			t.Errorf("%s: %d", n, c)
		}
	}
	if c, _, _ := h.post("/settings", h.stepVals(sec, tok, 30, limit("1"))); c != 303 {
		t.Errorf("with a code: %d", c)
	}
	if _, b, _ := h.get("/settings/security?s=account"); strings.Contains(b, "minlength") {
		t.Error("without a minimum the form must not ask for one")
	}
	if c, _, loc := h.post("/settings", h.stepVals(sec, tok, 30, change("abc"))); c != 303 || loc != "/login" {
		t.Errorf("a short password is allowed: %d %s", c, loc)
	}
}

// Notifications count the containers of a Docker host too, so its Update button must open exactly those.
func TestNotificationUpdatesWhatItNames(t *testing.T) {
	e := newWhenEnv(t, "manual", flowCfg)
	e.h.st.SaveResult(e.id, checks.Result{Checked: time.Now(), Pending: []string{"web: newer image"}, FoundAll: true,
		Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}}})
	cs, _ := e.h.srv.cards()
	o := e.h.srv.overviewData(cs, 0)
	if len(o.Attn) != 1 || o.Attn[0].Href != "/updates/start?sel="+itoa(e.id)+":c:web" {
		t.Errorf("%+v", o.Attn)
	}
}

// The table on the Overview has the same Start and Stop as the one on Systems, but never waits for a host that is off.
func TestOverviewOffersStartAndStop(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"control": "1"})
	ok := checks.Result{Checked: time.Now(), Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}}}
	e.h.st.SaveResult(e.id, ok)
	stop := "/containers/" + itoa(e.id) + "/" + ctrID + "/stop?n=web"
	_, b, _ := e.h.get("/")
	has(t, b, stop)
	ok.Err = errors.New("connection refused")
	e.h.st.SaveResult(e.id, ok)
	if _, b, _ = e.h.get("/"); strings.Contains(b, stop) {
		t.Error("the Overview asked a host that did not answer its last check")
	}
}
