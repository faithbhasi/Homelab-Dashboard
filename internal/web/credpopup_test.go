package web

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
	"github.com/faithbhasi/homelab-dashboard/internal/updater"
)

func pinnedCfg(more ...string) map[string]string {
	m := map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey}
	for i := 0; i+1 < len(more); i += 2 {
		m[more[i]] = more[i+1]
	}
	return m
}

func (e *whenEnv) creds() string { return "/systems/" + itoa(e.id) + "/credentials" }

func (e *whenEnv) saveLogin(t *testing.T, user string) {
	t.Helper()
	if c, b, _ := e.h.post(e.creds(), url.Values{"csrf": {e.tok}, "action": {"login-save"}, "ssh_user": {user}, "ssh_password": {"hunter2-secret"}}); c != 303 {
		t.Fatalf("save: %d %.600s", c, b)
	}
}

func TestCredentialsPopupSavesShowsAndForgetsTheUpdateLogin(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.saveLogin(t, "faith")
	_, page, _ := e.h.get(e.creds())
	if !strings.Contains(page, "Saved login: <b>faith</b>, changed") {
		t.Fatalf("the popup must name the saved login and its age: %s", page)
	}
	if strings.Contains(page, "hunter2-secret") {
		t.Fatal("a saved value reached the browser")
	}
	if c, _, _ := e.h.post(e.creds(), url.Values{"csrf": {e.tok}, "action": {"login-forget"}}); c != 303 || e.h.srv.storedUser(e.id) != "" {
		t.Fatalf("forget: %d", c)
	}
	tg, _ := e.h.st.Target(e.id)
	if tg.Mode().AtLeast(jobs.TrustArmed) {
		t.Fatal("a system without a login cannot stay armed")
	}
}

func TestSavingALoginFollowsItsSwitchAndNeedsAPinnedMachine(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.h.askFor(askSaveLogin)
	f := url.Values{"csrf": {e.tok}, "action": {"login-save"}, "ssh_user": {"faith"}, "ssh_password": {"pw"}}
	if c, _, _ := e.h.post(e.creds(), f); c != 401 || e.h.srv.storedUser(e.id) != "" {
		t.Fatalf("the switch must be enforced: %d", c)
	}
	n := newWhenEnv(t, "manual", nil)
	f["csrf"] = []string{n.tok}
	for _, p := range []string{n.creds(), "/systems/" + itoa(n.id) + "/login"} {
		if c, _, _ := n.h.post(p, f); c != 400 || n.h.srv.storedUser(n.id) != "" {
			t.Fatalf("%s: no login may be saved for a machine whose host key is not known: %d", p, c)
		}
	}
}

func TestPinningFromThePopupShowsTheFingerprintFirst(t *testing.T) {
	e := newWhenEnv(t, "manual", nil)
	addr := hostKeyServer(t)
	f := url.Values{"csrf": {e.tok}, "action": {"pin"}, "addr": {addr}}
	c, page, _ := e.h.post(e.creds(), f)
	m := regexp.MustCompile(`name="trust" value="(SHA256:[^"]+)"`).FindStringSubmatch(page)
	if c != 200 || m == nil {
		t.Fatalf("no fingerprint to confirm: %d", c)
	}
	if tg, _ := e.h.st.Target(e.id); tg.Config["patch_host_key"] != "" {
		t.Fatal("pinned before anyone confirmed")
	}
	f.Set("trust", strings.ReplaceAll(m[1], "&#43;", "+"))
	if c, _, _ := e.h.post(e.creds(), f); c != 200 {
		t.Fatalf("pin: %d", c)
	}
	if tg, _ := e.h.st.Target(e.id); tg.Config["patch_host_key"] == "" || tg.Config["patch_addr"] != addr {
		t.Fatal("not pinned")
	}
}

func TestSavedLoginIsForgottenWhenTheAddressChanges(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg("host_addr", "10.0.0.7"))
	e.saveLogin(t, "faith")
	j := &jobs.Job{Name: "weekly", Kind: jobs.KindOS, TargetID: e.id, State: jobs.Armed, When: jobs.When{Mode: jobs.ModeWindow, Days: 1, Start: "03:00"}}
	e.h.st.SaveJob(j)
	e.h.st.SetMode(e.id, jobs.TrustScheduled)
	e.h.srv.Vault.Put(sched.JobKey(j.ID), []byte("typed"), 1<<40)
	tg, _ := e.h.st.Target(e.id)
	if c, _, _ := e.h.post("/systems/"+itoa(e.id), url.Values{"csrf": {e.tok}, "name": {"VM"}, "url": {"http://10.0.0.66:2375"}, "host_addr": {"10.0.0.66"}, "stats": {"1"}, "action": {"save"}}); c != 200 {
		t.Fatalf("edit: %d", c)
	}
	if e.h.srv.storedUser(e.id) != "" || e.h.srv.Vault.Has(sched.JobKey(j.ID)) {
		t.Fatal("the login would now go to another machine")
	}
	now, _ := e.h.st.Target(e.id)
	if now.Mode().AtLeast(jobs.TrustArmed) || now.Config["patch_addr"] == tg.Config["patch_addr"] {
		t.Fatalf("mode %s, update address %q", now.Mode(), now.Config["patch_addr"])
	}
	if g, _ := e.h.st.Job(j.ID); !g.Paused {
		t.Fatal("a schedule without a login must pause")
	}
	if log := e.h.auditLog(); !strings.Contains(log, "login-forgotten") {
		t.Fatal("not in the audit log")
	}
}

func TestEditingAnAddressAsksForTheCheckCredentialAgain(t *testing.T) {
	h := newHarness(t)
	h.login()
	tok := h.csrf("/systems")
	cfg := map[string]string{"url": "https://10.0.0.1:8006", "node": "pve1", "token_id": "a@pve!b", "tls_pin": strings.Repeat("ab", 32)}
	id, _ := h.st.CreateTarget("pve", "proxmox", cfg)
	h.st.SetTargetSecret(id, h.srv.Box.Seal([]byte("check-token"), store.Target{ID: id}.AAD()))
	var sent []string
	h.srv.Runner.Check = func(ctx context.Context, kind string, c map[string]string, sec []byte) checks.Result {
		sent = append(sent, c["url"]+" "+string(sec))
		return checks.Result{}
	}
	f := url.Values{"csrf": {tok}, "name": {"pve"}, "url": {"https://10.0.0.66:8006"}, "node": {"pve1"}, "token_id": {"a@pve!b"}, "tls_pin": {cfg["tls_pin"]}, "action": {"save"}}
	c, page, _ := h.post("/systems/"+itoa(id), f)
	if c != 400 || !strings.Contains(page, "again") || len(sent) != 0 {
		t.Fatalf("%d, sent %v", c, sent)
	}
	if tg, _ := h.st.Target(id); tg.Config["url"] != cfg["url"] || tg.SecretSealed == "" {
		t.Fatal("a refused edit must change nothing")
	}
	f.Set("secret", "new-token")
	if c, _, _ := h.post("/systems/"+itoa(id), f); c != 200 || len(sent) == 0 || strings.Contains(strings.Join(sent, ""), "check-token") {
		t.Fatalf("%d, sent %v", c, sent)
	}
}

func TestCheckCredentialCanBeTestedChangedAndForgotten(t *testing.T) {
	h := newHarness(t)
	h.login()
	tok := h.csrf("/systems")
	id, _ := h.st.CreateTarget("nas", "truenas", map[string]string{"host": "10.0.0.5"})
	p := "/systems/" + itoa(id) + "/credentials"
	h.srv.Runner.Check = func(ctx context.Context, kind string, c map[string]string, sec []byte) checks.Result {
		if string(sec) != "good" {
			return checks.Result{Err: errors.New("denied")}
		}
		return checks.Result{}
	}
	do := func(a, sec string) (int, string) {
		c, b, _ := h.post(p, url.Values{"csrf": {tok}, "action": {a}, "secret": {sec}})
		return c, b
	}
	if c, _ := do("check-save", "bad"); c != 400 {
		t.Fatalf("a credential that does not work was saved: %d", c)
	}
	if c, _ := do("check-save", "good"); c != 303 {
		t.Fatalf("save: %d", c)
	}
	if c, b := do("check-test", ""); c != 200 || !strings.Contains(b, "Works") || strings.Contains(b, `value="good"`) {
		t.Fatalf("test: %d", c)
	}
	if c, _ := do("check-forget", ""); c != 303 {
		t.Fatalf("forget: %d", c)
	}
	if tg, _ := h.st.Target(id); tg.SecretSealed != "" {
		t.Fatal("still there")
	}
	if c, _ := do("login-save", ""); c != 400 {
		t.Fatalf("Lighthouse does not update a NAS, so it takes no update login: %d", c)
	}
}

func TestAContainersPopupPointsToItsHost(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.h.st.SyncItems(e.id, []checks.Found{{Kind: "container", Name: "web", Key: "web"}}, true)
	its, _ := e.h.st.Items(e.id)
	if len(its) != 1 {
		t.Fatal("no item")
	}
	_, page, _ := e.h.get(e.creds() + "?item=" + itoa(its[0].ID))
	if !strings.Contains(page, "uses the login of") || !strings.Contains(page, `href="`+e.creds()+`"`) || strings.Contains(page, `name="ssh_password"`) {
		t.Fatalf("a container has no login of its own: %s", page)
	}
	for _, p := range []string{"/systems", "/automation"} {
		if _, b, _ := e.h.get(p); !strings.Contains(b, e.creds()) {
			t.Errorf("%s has no Credentials button", p)
		}
	}
}

func TestSetUpSavedUpdatesInstallsTheHelper(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	f := url.Values{"csrf": {e.tok}, "action": {"setup"}, "ssh_user": {"faith"}, "ssh_password": {"hunter2-secret"}}
	if c, b, _ := e.h.post(e.creds(), f); c != 200 || !strings.Contains(b, "Saved login: <b>faith</b>") {
		t.Fatalf("setup: %d", c)
	}
	all := strings.Join(e.cmds, "\n")
	for _, want := range []string{updater.HelperScript(), updater.Sudoers("faith")} {
		if !strings.Contains(all, base64.StdEncoding.EncodeToString([]byte(want))) {
			t.Error("the machine did not get the file Lighthouse shows")
		}
	}
	if v, i := strings.Index(all, "visudo -c"), strings.Index(all, "/etc/sudoers.d/lighthouse"); v < 0 || i < v {
		t.Error("a sudoers file must be checked before it goes live")
	}
	if strings.Contains(all, "hunter2-secret") {
		t.Error("the password is on a command line")
	}
	if tg, _ := e.h.st.Target(e.id); tg.Config["helper"] != "1" {
		t.Error("the helper is not remembered")
	}
}

type failRoot struct{ whenExec }

func (failRoot) Root(context.Context, string) (string, error) { return "", errors.New("exit 1") }

func TestAFailedSetupChangesNothingHere(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.h.srv.Sched.Dial = func(context.Context, string, ssh.PublicKey, patch.Cred) (patch.Executor, error) {
		return failRoot{whenExec{e}}, nil
	}
	c, _, _ := e.h.post(e.creds(), url.Values{"csrf": {e.tok}, "action": {"setup"}, "ssh_user": {"faith"}, "ssh_password": {"pw"}})
	tg, _ := e.h.st.Target(e.id)
	if c != 502 || tg.Config["helper"] == "1" || e.h.srv.storedUser(e.id) != "" {
		t.Fatalf("%d helper=%q", c, tg.Config["helper"])
	}
}

func TestTheUpdatePopupIsFilledInTheFirstTime(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"host_addr": "10.0.0.7"})
	_, page, _ := e.h.get(e.preview(t, url.Values{"item": {"c:web"}}))
	if !strings.Contains(page, `name="addr_`+itoa(e.id)+`" value="10.0.0.7"`) || !strings.Contains(page, `name="ssh_user_`+itoa(e.id)+`" value="lighthouse"`) {
		t.Fatal("address and user name must be filled in")
	}
}

func TestALoginTypedOnceDoesNotReplaceTheSavedOne(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.saveLogin(t, "faith")
	loc := e.preview(t, url.Values{"item": {"c:web"}})
	if c, _, _ := e.h.post(loc+"/run", url.Values{"csrf": {e.tok}, "when": {"now"}, "ssh_user_" + itoa(e.id): {"guest"}, "ssh_password_" + itoa(e.id): {"pw"}}); c != 303 {
		t.Fatalf("run: %d", c)
	}
	for i := 0; i < 100; i++ { // until the update is over
		if js, _ := e.h.st.ActiveJobs(); len(js) == 0 && e.h.srv.Sched.Engine.Current() == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if u := e.h.srv.storedUser(e.id); u != "faith" {
		t.Fatalf("saved login is now %q", u)
	}
	_, page, _ := e.h.get(e.preview(t, url.Values{"item": {"c:web"}}))
	if !strings.Contains(page, `name="ssh_user_`+itoa(e.id)+`" value="guest"`) || !strings.Contains(page, "stored login: faith") {
		t.Fatal("the popup must offer the name typed last, and still say which login is saved")
	}
}

// The one thing a check may do with the update login: ask a Docker host whether it waits for a restart.
func TestACheckReadsOnlyTheRestartFlagWithTheUpdateLogin(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	const head, row = "Filesystem 1024-blocks Used Available Capacity Mounted on\n", "/dev/sda1 100 50 50 50% /\n"
	var out string
	var rerr, derr error
	dials := 0
	var ran []string
	e.h.srv.Sched.Dial = func(context.Context, string, ssh.PublicKey, patch.Cred) (patch.Executor, error) {
		dials++
		return flagExec{&out, &rerr, &ran}, derr
	}
	tg, _ := e.h.st.Target(e.id)
	e.h.st.SaveResult(e.id, checks.Result{Checked: time.Now(), Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}}})
	check := func(want ...string) {
		t.Helper()
		e.h.srv.readHost(context.Background(), tg, &checks.Result{})
		_, list, _ := e.h.get("/systems")
		if word := map[string]string{"Needed": "Restart needed", "Not needed": "No restart needed", "Not known": "Restart not known"}[want[0]]; !strings.Contains(list, word) {
			t.Errorf("%v: the table lacks %q", want, word)
		}
		_, det, _ := e.h.get("/systems/" + itoa(e.id) + "/details")
		if got := strings.Contains(list, "Restart needed"); got != (want[0] == "Needed") {
			t.Errorf("%v: the table says restart needed: %v", want, got)
		}
		has(t, det, "<dt>Restart</dt>")
		has(t, det, want...)
	}

	check("Not known", "save an update login")
	if dials != 0 {
		t.Fatal("signed in without a saved login")
	}
	e.saveLogin(t, "faith")
	dials, ran = 0, nil // saving tries the login
	exit := errors.New("exit 1")
	out, rerr = head+row+row+row, nil
	check("Needed")
	out, rerr = head+row+row, exit
	check("Not needed")
	out, rerr = head+row, exit // not Debian or Ubuntu
	check("Not known")
	out, rerr = "refused\n", exit
	check("Not known")
	for _, c := range ran {
		if c != "'tail' '-n' '1' '/proc/uptime'" && c != "'sh' '-c' "+shq(checks.AptHistory) && c != "'df' '-Pk' '/' '/etc/debian_version' '/run/reboot-required'" && c != "'env' 'LC_ALL=C' 'apt' 'list' '--upgradable'" {
			t.Errorf("a check ran %q", c)
		}
	}

	// a wrong password every few minutes would get Lighthouse locked out of the machine
	derr = errors.New("ssh: handshake failed: ssh: unable to authenticate")
	check("Not known", "refused")
	n := dials
	check("Not known", "refused")
	if dials != n {
		t.Error("tried a refused login again")
	}
	derr, out, rerr = nil, head+row+row+row, nil
	e.saveLogin(t, "faith")
	check("Needed")

	e.h.st.SetSetting(bootKey(e.id), "1765594800")
	// forgetting the login forgets what was read with it
	e.h.post(e.creds(), url.Values{"csrf": {e.tok}, "action": {"login-forget"}})
	check("Not known", "save an update login")
	if v := e.h.st.Setting(bootKey(e.id), ""); v != "" {
		t.Errorf("still knows when the machine started: %q", v)
	}
}

type flagExec struct {
	out *string
	err *error
	ran *[]string
}

func (f flagExec) Root(_ context.Context, cmd string) (string, error) {
	*f.ran = append(*f.ran, cmd)
	return *f.out, *f.err
}
func (flagExec) Close() error { return nil }
