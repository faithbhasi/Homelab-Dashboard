package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

func TestTheLogIsKeptAsLongAsChosen(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	h.askFor()
	tok := h.csrf("/")
	for _, ago := range []time.Duration{time.Hour, 5 * time.Hour, 60 * time.Hour} {
		h.st.AuditAt(time.Now().Add(-ago), "admin", "settings", "ago "+ago.String())
	}
	f := func(n, unit string) url.Values { return url.Values{"csrf": {tok}, "keep_n": {n}, "keep_unit": {unit}} }
	for _, c := range []struct {
		n, unit string
		want    int
	}{{"0", "days", 400}, {"x", "days", 400}, {"3", "weeks", 400}, {"11", "years", 400}, {"99999999999", "years", 400}, {"2", "years", 303}, {"2", "days", 401}} {
		if got, _, _ := h.post("/settings/audit", f(c.n, c.unit)); got != c.want {
			t.Errorf("%s %s: %d, want %d", c.n, c.unit, got, c.want)
		}
	}
	if !strings.Contains(h.auditLog(), "ago 60h") {
		t.Fatal("a refused change must not remove anything")
	}
	if c, _, _ := h.post("/settings/audit", h.stepVals(sec, tok, 30, f("2", "days"))); c != 303 {
		t.Fatalf("with a code: %d", c)
	}
	if l := h.auditLog(); strings.Contains(l, "ago 60h") || !strings.Contains(l, "ago 5h") || !strings.Contains(l, "audit-keep") {
		t.Errorf("after 2 days: %s", l)
	}
	_, page, _ := h.get("/settings/audit")
	has(t, page, `name="keep_n"`, `value="2"`, `<option value="days" selected>`)

	// it goes on by itself
	h.st.SetSetting("audit_keep", "3 hours")
	h.st.Prune(time.Now())
	if l := h.auditLog(); strings.Contains(l, "ago 5h") || !strings.Contains(l, "ago 1h") {
		t.Errorf("after 3 hours: %s", l)
	}
}

func TestMoreThanAYearCanBeOpened(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	h.st.SetSetting("audit_keep", "3 years")
	old := time.Now().AddDate(-2, 0, 0)
	h.st.AuditAt(old, "admin", "settings", "two years old")
	h.st.Prune(time.Now())
	_, page, _ := h.get("/settings/audit")
	has(t, page, "24 months ago")
}

// The checks of a system are part of its recent activity, but many of them must not push the rest out.
func TestASystemsActivityShowsItsLastCheck(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	h.st.CreateTarget("nas", "truenas", map[string]string{"host": "10.0.0.2"})
	h.st.Audit("admin", "system-edited", "nas")
	h.srv.Runner.Check = checkStub(func() checks.Result { return checks.Result{Checked: time.Now(), Pending: []string{"a", "b"}} })
	for range 8 {
		h.srv.Runner.ScanAll(t.Context(), "schedule")
	}
	l := h.srv.systemLog("nas")
	if len(l) != 2 || l[0].Action != "Checked for updates" || l[0].Detail != "2 updates" || l[1].Action != "Changed a system" {
		t.Errorf("%+v", l)
	}
	h.st.AuditCheck("schedule", "", store.CheckRun{Systems: []store.CheckSys{{Name: "nas", Err: "refused"}}})
	if l = h.srv.systemLog("nas"); l[0].Detail != "Failed: refused" {
		t.Errorf("%+v", l[0])
	}
}
