package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

// Customise is a drop-down under its button: no title, no close button, every action is a link.
func TestCustomiseIsADropDown(t *testing.T) {
	h := newHarness(t)
	h.login()
	_, body, _ := h.get("/")
	if !strings.Contains(body, `id="editmenu" popover class="dropmenu"`) || strings.Contains(body, "<h3>Customise the overview") {
		t.Fatalf("Customise must be an untitled drop-down")
	}
}

// /automation lands on Scripts & patching, with that tab first; the old links still work.
func TestAutomationTabOrderAndLanding(t *testing.T) {
	h := newHarness(t)
	h.login()
	_, body, _ := h.get("/automation")
	body = body[strings.Index(body, `aria-label="Automation views"`):]
	a, b, c := strings.Index(body, ">Scripts &amp; patching<"), strings.Index(body, ">Armed &amp; schedules<"), strings.Index(body, ">Jobs<")
	if !(a > 0 && a < b && b < c) {
		t.Fatalf("tab order wrong: %d %d %d", a, b, c)
	}
	if !strings.Contains(body, `aria-current="page">Scripts &amp; patching`) {
		t.Error("Scripts & patching must be the landing tab")
	}
	_, body, _ = h.get("/automation?view=schedules")
	if !strings.Contains(body, `aria-current="page">Armed &amp; schedules`) || !strings.Contains(body, "Update schedule") {
		t.Error("the schedules view and its empty-state text")
	}
	for _, old := range []string{"/automation?view=updates", "/automation?view=scripts", "/automation?view=jobs"} {
		if c, _, _ := h.get(old); c != 200 {
			t.Errorf("%s: %d", old, c)
		}
	}
}

// Updates that are merely waiting never count on the Automation badge.
func TestAutomationBadgeIgnoresPendingUpdates(t *testing.T) {
	h := newHarness(t)
	h.login()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy"})
	h.st.SaveResult(id, checks.Result{Checked: time.Now(), Pending: []string{"a", "b", "c"}})
	if n := h.srv.navBadges()["/automation"]; n != 0 {
		t.Fatalf("badge %d, want 0", n)
	}
}

// Removing a system asks first, naming it.
func TestRemoveSystemAsksFirst(t *testing.T) {
	h := newHarness(t)
	h.login()
	id, _ := h.st.CreateTarget("Plex box", "docker", map[string]string{"url": "http://proxy"})
	tok := h.csrf("/systems")
	c, body, _ := h.post("/systems/"+itoa(id)+"/delete", url.Values{"csrf": {tok}})
	if c != 200 || !strings.Contains(body, "Remove Plex box?") {
		t.Fatalf("want a confirmation naming the system, got %d", c)
	}
	if _, err := h.st.Target(id); err != nil {
		t.Fatal("removed without confirmation")
	}
	if c, _, _ := h.post("/systems/"+itoa(id)+"/delete", url.Values{"csrf": {tok}, "confirm": {"1"}}); c != 303 {
		t.Fatalf("confirmed removal: %d", c)
	}
	if _, err := h.st.Target(id); err == nil {
		t.Fatal("still there after confirming")
	}
}

// Turning on "Allow power actions" needs the password and a fresh code; leaving it as it is does not.
func TestEnablingPowerControlAsksForPasswordAndCode(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	id, _ := h.st.CreateTarget("Rack", "proxmox", map[string]string{"url": "http://127.0.0.1:1", "node": "pve1", "token_id": "ro@pve!mon", "control": "0"})
	tok := h.csrf("/systems")
	form := url.Values{"csrf": {tok}, "name": {"Rack"}, "url": {"http://127.0.0.1:1"}, "node": {"pve1"}, "token_id": {"ro@pve!mon"}, "control": {"1"}, "action": {"save"}}
	c, body, _ := h.post("/systems/"+itoa(id), form)
	if c != 401 || !strings.Contains(body, "password or the authenticator code") {
		t.Fatalf("turning on power control without a code: %d", c)
	}
	if tg, _ := h.st.Target(id); tg.Config["control"] == "1" {
		t.Fatal("power control was switched on without a code")
	}
	h.post("/systems/"+itoa(id), h.stepVals(sec, tok, 30, form))
	audit, _ := h.st.AuditList(50)
	found := false
	for _, a := range audit {
		if a.Action == "control-enabled" {
			found = true
		}
	}
	if !found {
		t.Fatal("the step-up passed but nothing was audited")
	}
}

// Outside edit mode the board is content-sized (no tall blank widgets); edit mode keeps the fixed grid.
func TestBoardFitsItsContentOutsideEditMode(t *testing.T) {
	h := newHarness(t)
	h.login()
	_, body, _ := h.get("/")
	if !strings.Contains(body, `class="board fit"`) {
		t.Error("the Overview board must be content-sized")
	}
	_, body, _ = h.get("/?edit=1")
	if strings.Contains(body, `class="board fit"`) || !strings.Contains(body, `board editing`) {
		t.Error("edit mode keeps the fixed grid")
	}
}

// Dropping a tile in a new place or group saves the new order on the server.
func TestAppsOrderSavesOrderAndGroup(t *testing.T) {
	h := newHarness(t)
	h.login()
	tok := h.csrf("/apps")
	for _, n := range []string{"One", "Two", "Three"} {
		h.post("/apps", url.Values{"csrf": {tok}, "name_new": {n}, "url_new": {"http://10.0.0.1"}, "group_new": {"A"}})
	}
	apps := h.srv.loadApps()
	if len(apps) != 3 {
		t.Fatalf("%d apps", len(apps))
	}
	order := `[{"id":` + itoa(int64(apps[2].ID)) + `,"group":"B"},{"id":` + itoa(int64(apps[0].ID)) + `,"group":"A"},{"id":9999,"group":"A"}]`
	c, body, _ := h.post("/apps/order", url.Values{"csrf": {tok}, "order": {order}})
	if c != 200 || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("order: %d %s", c, body)
	}
	got := h.srv.loadApps()
	if got[0].Name != "Three" || got[0].Group != "B" || got[1].Name != "One" || got[2].Name != "Two" || len(got) != 3 {
		t.Fatalf("order not applied: %+v", got)
	}
	if c, _, _ := h.post("/apps/order", url.Values{"csrf": {"bad"}, "order": {order}}); c == 200 {
		t.Fatal("the order needs the CSRF token")
	}
}
