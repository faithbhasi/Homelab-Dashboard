package web

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
)

func (e *whenEnv) typed() url.Values {
	tid := itoa(e.id)
	return url.Values{"csrf": {e.tok}, "ssh_user_" + tid: {"faith"}, "ssh_password_" + tid: {"pw"}}
}

// With no mode ever set, Update now works with a typed login and no password or code.
func TestUpdateNowNeedsNoModeAndNoCode(t *testing.T) {
	e := newWhenEnv(t, "", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	loc := e.preview(t, url.Values{"item": {"c:web"}})
	if c, b, to := e.h.post(loc+"/run", e.typed()); c != 303 || !strings.HasPrefix(to, "/updates/") {
		t.Fatalf("update now: %d %.300s", c, b)
	}
}

func TestLockedSystemIsRefused(t *testing.T) {
	e := newWhenEnv(t, "notify", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	c, _, _ := e.h.post("/systems/"+itoa(e.id)+"/update", url.Values{"csrf": {e.tok}, "item": {"c:web"}})
	if c == 303 {
		if js, _ := e.h.st.ActiveJobs(); len(js) != 0 {
			t.Fatal("a locked system must not get a job")
		}
	}
}

func TestRememberWithOSNeedsTheHelper(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	loc := e.preview(t, url.Values{})
	form := e.typed()
	form.Set("remember", "1")
	if c, b, _ := e.h.post(loc+"/run", e.h.stepVals(e.sec, e.tok, 30, form)); c != 400 || !strings.Contains(b, "helper") {
		t.Fatalf("remember with an OS job and no helper: %d", c)
	}
}

func TestStoredLoginTurnsOnMFAForUpdateNow(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey, "helper": "1"})
	loc := e.preview(t, url.Values{"item": {"c:web"}})
	form := e.typed()
	form.Set("remember", "1")
	form.Set("when", "now")
	if c, b, _ := e.h.post(loc+"/run", e.h.stepVals(e.sec, e.tok, 30, form)); c != 303 {
		t.Fatalf("remember: %d %.300s", c, b)
	}
	loc = e.preview(t, url.Values{"item": {"c:web"}})
	if c, _, _ := e.h.post(loc+"/run", url.Values{"csrf": {e.tok}}); c != 401 {
		t.Fatalf("with a stored login, a plain update now must ask for proof: %d", c)
	}
}

func TestLegacyPatchURLsRedirect(t *testing.T) {
	e := newWhenEnv(t, "manual", nil)
	id := itoa(e.id)
	if c, _, to := e.h.get("/patch/" + id); c != 303 && c != 302 || !strings.HasPrefix(to, "/updates/start") {
		t.Errorf("GET /patch: %d %q", c, to)
	}
	if c, _, to := e.h.post("/patch/"+id+"/enable", url.Values{"csrf": {e.tok}}); c != 303 || !strings.HasPrefix(to, "/updates/start") {
		t.Errorf("POST enable: %d %q", c, to)
	}
	if c, _, to := e.h.post("/patch/runs/5/cancel", url.Values{"csrf": {e.tok}}); c != 307 || to != "/jobs/5/cancel-timer" {
		t.Errorf("cancel: %d %q", c, to)
	}
}

func TestPlainFailureWords(t *testing.T) {
	for in, want := range map[string]string{
		"ssh: handshake failed: ssh: unable to authenticate": "login",
		"connect: connection refused":                        "refused",
	} {
		got := strings.ToLower(sched.Plain(errors.New(in)))
		if !strings.Contains(got, want) {
			t.Errorf("Plain(%q) = %q, want it to mention %q", in, got, want)
		}
	}
	if sched.Plain(errors.New("odd")) == "" {
		t.Error("an unknown error still needs words")
	}
}

func TestEngineExplainStoresThePlainReason(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	if e.h.srv.Sched.Engine.Explain == nil {
		t.Fatal("the engine must translate failures into plain words")
	}
	if got := e.h.srv.Sched.Engine.Explain(errors.New("connect: connection refused")); got == "" || got == "connect: connection refused" {
		t.Errorf("not translated: %q", got)
	}
	_ = jobs.Armed
	_ = time.Second
}

func TestTestConnectionReportsFirstFailure(t *testing.T) {
	e := newWhenEnv(t, "manual", nil)
	loc := e.preview(t, url.Values{"item": {"c:web"}})
	c, body, _ := e.h.post(loc+"/test", e.typed())
	if c != 200 || !strings.Contains(body, "✗") {
		t.Fatalf("test connection with no address: %d %.300s", c, body)
	}
}
