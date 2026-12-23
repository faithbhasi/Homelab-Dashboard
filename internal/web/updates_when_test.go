package web

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"html"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// hostKeyServer is an SSH server that only offers its host key, so the host-key scan has something to read.
func hostKeyServer(t *testing.T) string {
	_, hp, _ := ed25519.GenerateKey(rand.Reader)
	hs, _ := ssh.NewSignerFromKey(hp)
	cfg := &ssh.ServerConfig{NoClientAuth: false, PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	cfg.AddHostKey(hs)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				if _, chans, reqs, err := ssh.NewServerConn(nc, cfg); err == nil {
					go ssh.DiscardRequests(reqs)
					go func() {
						for ch := range chans {
							ch.Reject(ssh.Prohibited, "no")
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().String()
}

type whenEnv struct {
	h     *harness
	sec   []byte
	tok   string
	id    int64
	mu    sync.Mutex
	cmds  []string
	reply func(cmd string) string
}

func newWhenEnv(t *testing.T, mode string, cfg map[string]string) *whenEnv {
	h := newHarness(t)
	e := &whenEnv{h: h, sec: h.login()}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" { // start, stop, restart
			w.WriteHeader(204)
			return
		}
		json.NewEncoder(w).Encode([]map[string]any{updCompose("Up 2 hours", "sha256:"+strings.Repeat("a", 64))})
	}))
	t.Cleanup(proxy.Close)
	c := map[string]string{"url": proxy.URL, "mode": mode}
	for k, v := range cfg {
		c[k] = v
	}
	e.id, _ = h.st.CreateTarget("VM", "docker", c)
	h.srv.Sched.Dial = func(ctx context.Context, addr string, hk ssh.PublicKey, c patch.Cred) (patch.Executor, error) {
		return whenExec{e}, nil
	}
	e.tok = h.csrf("/systems")
	return e
}

type whenExec struct{ e *whenEnv }

func (x whenExec) Root(ctx context.Context, cmd string) (string, error) {
	x.e.mu.Lock()
	defer x.e.mu.Unlock()
	x.e.cmds = append(x.e.cmds, cmd)
	switch {
	case strings.Contains(cmd, "systemd-run"):
		return "ok\n", nil
	case strings.Contains(cmd, "docker info"):
		return "false\n", nil
	case strings.Contains(cmd, "'df'"):
		return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 100000000 5000000 95000000 5% /\n", nil
	}
	if x.e.reply != nil {
		return x.e.reply(cmd), nil
	}
	return "", nil
}
func (whenExec) Close() error { return nil }

func (e *whenEnv) preview(t *testing.T, extra url.Values) string {
	v := url.Values{"csrf": {e.tok}}
	for k, x := range extra {
		v[k] = x
	}
	c, _, loc := e.h.post("/systems/"+itoa(e.id)+"/update", v)
	if c != 303 {
		t.Fatalf("preview: %d", c)
	}
	return loc
}

func TestArmForATimeNeedsPasswordAndCodeAndHoldsTheLogin(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	e.h.askFor(askArm, askSchedule, askSaveLogin)
	sec := e.sec
	loc := e.preview(t, url.Values{"item": {"c:web"}})
	at := time.Now().Add(3 * time.Hour).Format("2006-01-02T15:04")
	form := url.Values{"csrf": {e.tok}, "when": {"at"}, "at": {at}, "ssh_user_" + itoa(e.id): {"faith"}, "ssh_password_" + itoa(e.id): {"pw"}}
	if c, _, _ := e.h.post(loc+"/run", form); c != 401 {
		t.Fatalf("arming for a time needs the password and a code: %d", c)
	}
	if js, _ := e.h.st.ActiveJobs(); len(js) != 0 {
		t.Fatal("nothing may be armed without them")
	}
	good := e.h.stepVals(sec, e.tok, 30, form)
	c, _, to := e.h.post(loc+"/run", good)
	if c != 303 || !strings.HasPrefix(to, "/updates/") {
		t.Fatalf("arm: %d %q", c, to)
	}
	// the same dialog confirms it in words
	if _, page, _ := e.h.get(to); !strings.Contains(page, "Armed for ") || !strings.Contains(page, " (in ") {
		t.Errorf("the dialog must say when it is armed: %s", page[strings.Index(page, "updbody"):][:1500])
	}
	js, _ := e.h.st.ActiveJobs()
	if len(js) != 1 || js[0].State != jobs.Armed || js[0].When.Mode != jobs.ModeAt || js[0].Next.IsZero() {
		t.Fatalf("jobs: %+v", js)
	}
	if !e.h.srv.Vault.Has("job:" + itoa(js[0].ID)) {
		t.Error("the typed login is held in memory until the run")
	}
	if len(e.cmds) > 0 && strings.Contains(strings.Join(e.cmds, "|"), "'pull'") {
		t.Error("arming must not run the update")
	}
	// a time in the past is refused
	loc = e.preview(t, url.Values{"item": {"c:web"}})
	past := e.h.stepVals(sec, e.tok, 30, url.Values{"when": {"at"}, "at": {"2020-01-01T10:00"}, "ssh_user_" + itoa(e.id): {"faith"}, "ssh_password_" + itoa(e.id): {"pw"}})
	if c, _, _ := e.h.post(loc+"/run", past); c != 400 {
		t.Fatalf("past time: %d", c)
	}
}

// A schedule runs by itself, so it needs a stored login: typed and remembered now (with the password and a
// code), or stored earlier. Nobody has to switch a mode first.
func TestScheduleNeedsAStoredLoginAndSetsItUpItself(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey, "helper": "1"})
	e.h.askFor(askArm, askSchedule, askSaveLogin)
	sec := e.sec
	loc := e.preview(t, url.Values{"item": {"c:web"}})
	tid := itoa(e.id)
	win := url.Values{"repeat": {"weekly"}, "day": {"1"}, "time": {"03:30"}, "ssh_user_" + tid: {"faith"}, "ssh_password_" + tid: {"pw"}}
	if c, body, _ := e.h.post(loc+"/run", e.h.stepVals(sec, e.tok, 30, win)); c != 400 || !strings.Contains(body, "stored login") {
		t.Fatalf("a schedule with no stored login and nothing remembered: %d", c)
	}
	win.Set("remember", "1")
	form := e.h.stepVals(sec, e.tok, 30, win)
	form.Set("password", "wrong")
	if c, _, _ := e.h.post(loc+"/run", form); c != 401 {
		t.Fatalf("remembering a login needs the password and a code: %d", c)
	}
	if e.h.st.Cred(sched.SSHCredKey(e.id)) != "" {
		t.Fatal("nothing may be stored without them")
	}
	if c, _, to := e.h.post(loc+"/run", e.h.stepVals(sec, e.tok, 30, win)); c != 303 || !strings.HasPrefix(to, "/updates/") {
		t.Fatalf("schedule: %d %q", c, to)
	}
	if e.h.st.Cred(sched.SSHCredKey(e.id)) == "" {
		t.Fatal("the login must be stored, encrypted")
	}
	if tg, _ := e.h.st.Target(e.id); tg.Mode() != jobs.TrustScheduled {
		t.Fatalf("scheduling sets the system up for it: %s", tg.Mode())
	}
	_, page, _ := e.h.get(strings.TrimSuffix(loc, "/run"))
	if !strings.Contains(page, "Every Monday at 03:30") {
		t.Errorf("the dialog must say how often it runs: %.500s", page)
	}
}

func TestHostKeyIsScannedShownAndPinnedWithoutRetypingTheLogin(t *testing.T) {
	addr := hostKeyServer(t)
	e := newWhenEnv(t, "manual", nil)
	loc := e.preview(t, url.Values{"item": {"c:web"}})
	tid := itoa(e.id)
	first := url.Values{"csrf": {e.tok}, "addr_" + tid: {addr}, "ssh_user_" + tid: {"faith"}, "ssh_password_" + tid: {"pw"}}
	c, body, _ := e.h.post(loc+"/run", first)
	if c != 200 || !strings.Contains(body, "SHA256:") || !strings.Contains(body, "pin this key") {
		t.Fatalf("the fingerprint must be shown for approval: %d", c)
	}
	if tg, _ := e.h.st.Target(e.id); tg.Config["patch_host_key"] != "" {
		t.Fatal("a key must not be pinned before it is approved")
	}
	// the second press posts only the approval: the login is still held
	fpr := body[strings.Index(body, "SHA256:"):]
	fpr = html.UnescapeString(fpr[:strings.IndexAny(fpr, "<\"")]) // the page escapes + as &#43;; a browser decodes it
	second := url.Values{"csrf": {e.tok}, "addr_" + tid: {addr}, "trust_" + tid: {fpr}}
	if c, b, _ := e.h.post(loc+"/run", second); c != 303 {
		t.Fatalf("second press: %d (scan again: %v)", c, strings.Contains(b, "New host key"))
	}
	if tg, _ := e.h.st.Target(e.id); tg.Config["patch_host_key"] == "" || tg.Config["patch_addr"] != addr {
		t.Fatal("the approved key must be pinned")
	}
	if _, a, _ := e.h.get("/settings/audit"); !strings.Contains(a, "access-saved") {
		t.Fatal("audit")
	}
}

func TestPreflightWarningsNeedAConfirmBox(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	e.h.askFor()
	tid := itoa(e.id)
	loc := e.preview(t, url.Values{"reboot": {"if-needed"}})
	form := url.Values{"csrf": {e.tok}, "ssh_user_" + tid: {"faith"}, "ssh_password_" + tid: {"pw"}}
	c, body, _ := e.h.post(loc+"/run", form)
	if c != 200 || !strings.Contains(body, "live-restore") || !strings.Contains(body, `name="confirm_warn"`) {
		t.Fatalf("warnings must be shown with a confirm box: %d", c)
	}
	if js, _ := e.h.st.JobsInBatch(strings.TrimPrefix(loc, "/updates/")); len(js) == 0 || js[0].State != jobs.Preview {
		t.Fatal("nothing may start before the warnings are confirmed")
	}
	// the login is held, so only the confirmation is posted
	if c, _, _ := e.h.post(loc+"/run", url.Values{"csrf": {e.tok}, "confirm_warn": {"1"}}); c != 303 {
		t.Fatalf("confirmed: %d", c)
	}
}

func TestSheetHidesPasswordFieldsWithHasAndAppBadgeOpensIt(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	e.h.askFor(askArm)
	loc := e.preview(t, url.Values{"item": {"c:web"}})
	_, page, _ := e.h.get(loc)
	for _, want := range []string{`name="pane" value="now"`, `name="pane" value="at"`, `name="when" value="now"`, `name="when" value="at"`, `class="mfa`, `Arm an update`, `Commands`} {
		if !strings.Contains(page, want) {
			t.Errorf("sheet lacks %s", want)
		}
	}
	_, css, _ := e.h.get("/static/style.css")
	if !strings.Contains(css, ".updlg:has(input[name=pane][value=at]:checked) .mat") {
		t.Error("the CSS must show the password and code fields only for Arm")
	}
	// the app tile badge link opens the sheet for just that container
	c, _, to := e.h.get("/updates/start?sel=" + url.QueryEscape(itoa(e.id)+":c:web"))
	_ = c
	if !strings.HasPrefix(to, "/updates/") {
		t.Fatalf("badge link should open the sheet, got %q", to)
	}
}

func TestScheduleFromTheDialogArmsARecurringJobWithTheStoredLogin(t *testing.T) {
	e := newWhenEnv(t, "scheduled", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	srv := e.h.srv
	srv.Store.SetCred(sched.SSHCredKey(e.id), srv.Box.Seal(sched.EncodeCred(patch.Cred{User: "lh", Password: []byte("pw")}), store.CredAAD(sched.SSHCredKey(e.id))))
	loc := e.preview(t, url.Values{"item": {"c:web"}})
	win := url.Values{"repeat": {"weekly"}, "day": {"1", "4"}, "time": {"03:30"}}
	// Never cannot be scheduled
	srv.Store.SetContainerPolicy(e.id, "web", jobs.PolicyNever)
	if c, body, _ := e.h.post(loc+"/run", e.h.stepVals(e.sec, e.tok, 30, win)); c != 400 || !strings.Contains(body, "switched off") {
		t.Fatalf("a Never container cannot be scheduled: %d", c)
	}
	// Manual is set to Auto by scheduling it: that is the opt-in, and the step-up covered it
	srv.Store.SetContainerPolicy(e.id, "web", jobs.PolicyManual)
	c, bd, to := e.h.post(loc+"/run", e.h.stepVals(e.sec, e.tok, 30, win))
	if c != 303 || !strings.HasPrefix(to, "/updates/") {
		i := strings.Index(bd, `role="alert"`)
		t.Fatalf("schedule: %d %q %.300s", c, to, bd[max(i, 0):])
	}
	if p := srv.Store.ContainerPolicy(e.id, "web", "nginx:1.27"); p != jobs.PolicyAuto {
		t.Errorf("scheduling must set the container to Auto, got %s", p)
	}
	js, _ := e.h.st.ActiveJobs()
	if len(js) != 1 || !js[0].When.Recurring() || js[0].Trust != jobs.TrustScheduled || js[0].State != jobs.Armed || js[0].Next.IsZero() {
		t.Fatalf("jobs: %+v", js)
	}
}

func TestUpdatePopupHasTwoPanesAndTheStatusShowsCommandsThenLog(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	loc := e.preview(t, url.Values{"item": {"c:web"}})
	_, page, _ := e.h.get(loc)
	for _, want := range []string{`class="updgrid"`, `class="doarm"`, `class="donow"`, "Test connection", "Arm an update", "<summary>Commands</summary>"} {
		if !strings.Contains(page, want) {
			t.Errorf("popup lacks %s", want)
		}
	}
	if strings.Contains(page, `value="window"`) || strings.Contains(page, "Schedule") {
		t.Error("the popup must not offer a recurring schedule; that lives in Automation")
	}
	// Update now needs no code
	c, _, to := e.h.post(strings.TrimSuffix(loc, "/")+"/run", url.Values{"csrf": {e.tok}, "when": {"now"}, "ssh_user_" + itoa(e.id): {"faith"}, "ssh_password_" + itoa(e.id): {"pw"}})
	if c != 303 {
		t.Fatalf("update now: %d", c)
	}
	var body string
	for i := 0; i < 50; i++ {
		_, body, _ = e.h.get(to)
		if strings.Contains(body, "Finished") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(body, "<h4>Commands</h4>") || !strings.Contains(body, "<summary>Log</summary>") || strings.Index(body, "<h4>Commands</h4>") > strings.Index(body, "<summary>Log</summary>") {
		t.Error("the status must show Commands, then Log")
	}
}

func TestHostRebootNeedsPasswordAndCodeAndSendsTheCommand(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	base := "/systems/" + itoa(e.id) + "/power/reboot"
	if c, body, _ := e.h.get(base); c != 200 || !strings.Contains(body, "lh_code") {
		t.Fatalf("the reboot page must ask for a code: %d", c)
	}
	form := url.Values{"csrf": {e.tok}, "ssh_user": {"root"}, "ssh_password": {"pw"}}
	if c, _, _ := e.h.post(base, form); c != 401 {
		t.Fatalf("a reboot without password and code must be refused: %d", c)
	}
	e.mu.Lock()
	n := len(e.cmds)
	e.mu.Unlock()
	if n != 0 {
		t.Fatal("nothing may run without the code")
	}
	form.Set("lh_password", goodPW)
	form.Set("lh_code", auth.TOTP(e.sec, time.Now().Unix(), 6))
	if c, _, _ := e.h.post(base, form); c != 303 {
		t.Fatalf("reboot: %d", c)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.cmds) != 1 || e.cmds[0] != "systemctl reboot" {
		t.Fatalf("commands: %v", e.cmds)
	}
}

// The host key and the preflight warnings each need a second press. A code works once, so the password and
// code typed on the first press must still count on the second.
func TestASecondPressDoesNotAskForANewCode(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	e.h.askFor(askUpdate)
	loc := e.preview(t, url.Values{"reboot": {"if-needed"}})
	form := e.h.stepVals(e.sec, e.tok, 30, e.typed())
	form.Set("when", "now")
	if c, b, _ := e.h.post(loc+"/run", form); c != 200 || !strings.Contains(b, `name="confirm_warn"`) {
		t.Fatalf("warnings: %d", c)
	}
	if c, _, _ := e.h.post(loc+"/run", url.Values{"csrf": {e.tok}, "confirm_warn": {"1"}, "when": {"at"}, "remember": {"1"}}); c == 303 {
		t.Fatal("the confirmation covers only what was asked for")
	}
	e.h.askFor(askUpdate)
	if c, _, _ := e.h.post(loc+"/run", url.Values{"csrf": {e.tok}, "confirm_warn": {"1"}, "when": {"now"}}); c != 303 {
		t.Fatalf("confirmed: %d", c)
	}
}
