package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// alertsSent runs the sender until everything waiting is out and returns the messages.
func alertsSent(h *harness) string {
	var out []string
	h.srv.Runner.Send = func(_ context.Context, title, body string) error {
		out = append(out, title+"\n"+body)
		return nil
	}
	for len(h.srv.alertq) > 0 {
		h.srv.sendAlerts(context.Background(), <-h.srv.alertq)
	}
	return strings.Join(out, "\n")
}

func TestAlertBoxesAreSavedAndObeyed(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	_, page, _ := h.get("/settings/alerts")
	for _, e := range runner.AlertEvents {
		if !strings.Contains(page, `name="on_`+e.Key+`"`) {
			t.Errorf("no box for %s", e.Key)
		}
	}
	h.st.Audit("system", "login-failed", "user eve from 192.0.2.9")
	if got := alertsSent(h); got != "" {
		t.Fatalf("sent without being ticked: %s", got)
	}
	f := url.Values{"csrf": {tok}, "action": {"events"}, "on_signfail": {"1"}, "on_signout": {"1"}, "on_check": {"1"}, "on_security": {"1"}}
	if c, _, _ := h.post("/alerts", f); c != 303 {
		t.Fatal(c)
	}
	if runner.AlertOn(h.st, "updates") || !runner.AlertOn(h.st, "signfail") {
		t.Fatal("the boxes were not saved")
	}
	h.st.Audit("system", "login-failed", "user eve from 192.0.2.9")
	h.st.Audit("schedule", "job-failed", "Automatic update of web on Docker VM: no space")
	h.st.AuditCheck("schedule", "", store.CheckRun{Systems: []store.CheckSys{{Name: "Docker VM", Found: 2}, {Name: "Home", Err: "refused"}}})
	got := alertsSent(h)
	has(t, got, "Sign-in failed: user eve from 192.0.2.9", time.Now().Format("2 Jan 2006"), "Docker VM: 2 updates waiting", "Home: failed, refused")
	if strings.Contains(got, "no space") {
		t.Error("an unticked event was sent")
	}
	h.post("/alerts", url.Values{"csrf": {tok}, "action": {"events"}})
	has(t, alertsSent(h), "Changed what alerts are sent") // switching them off is itself told
	if c, _, _ := h.post("/alerts", url.Values{"csrf": {"wrong"}, "action": {"events"}}); c == 303 {
		t.Fatal("no form protection")
	}
}

func TestJobsThatRunByThemselvesHaveTheirOwnBoxes(t *testing.T) {
	for _, c := range []struct{ actor, action, want string }{
		{"schedule", "job-run", "autorun"}, {"schedule", "job-done", "autook"}, {"schedule", "job-rolled-back", "autofail"}, {"schedule:Nightly", "task-skipped", "autofail"},
		{"admin", "job-run", "run"}, {"admin", "job-done", "runok"}, {"admin", "job-failed", "runfail"}, {"admin", "update-at", "scheduled"}, {"admin", "task-create", "scheduled"},
		{"admin", "login", "signin"}, {"admin", "device-signout", "signout"}, {"admin", "update-now-denied", "signfail"}, {"system", "lockout", "signfail"},
		{"system", "state-crashed", "crashed"}, {"admin", "container-start-failed", "crashed"}, {"admin", "container-restart", "started"}, {"admin", "container-stop", ""},
		{"admin", "password-changed", "security"}, {"system", "alert-failed", ""}, {"admin", "job-armed", ""},
	} {
		if got := alertFor(store.AuditRow{Actor: c.actor, Action: c.action}); got != c.want {
			t.Errorf("%s by %s is %q, want %q", c.action, c.actor, got, c.want)
		}
	}
}

// A flood (somebody guessing passwords) must neither block the sign-in page nor flood the phone.
func TestAFloodOfEventsIsOneMessage(t *testing.T) {
	h := newHarness(t)
	h.st.SetSetting(runner.AlertKey("signfail"), "1")
	for range 1000 {
		h.st.Audit("system", "login-failed", "user eve from 192.0.2.9")
	}
	got := alertsSent(h)
	if n := strings.Count(got, "Lighthouse: "); n != 1 || len(got) > 1700 || !strings.Contains(got, "more") {
		t.Fatalf("%d messages, %d bytes", n, len(got))
	}
	h.srv.Runner.Send = func(context.Context, string, string) error { return errors.New("down") }
	h.srv.sendAlerts(context.Background(), "x: y")
	if rows, _ := h.st.AuditList(1); rows[0].Action != "alert-failed" {
		t.Fatal("a message that could not be sent is in the audit log")
	}
}
