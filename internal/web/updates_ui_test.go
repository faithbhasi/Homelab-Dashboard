package web

import (
	"context"
	"encoding/json"
	"github.com/faithbhasi/homelab-dashboard/internal/updater"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// stepVals are the fields a step-up needs: the password and a fresh authenticator code.
func (h *harness) stepVals(sec []byte, tok string, off int64, extra url.Values) url.Values {
	u, _ := h.st.UserByName("admin")
	h.st.SetUserTOTPStep(u.ID, 0)
	v := url.Values{"csrf": {tok}, "confirm": {"1"}, "password": {goodPW}, "code": {auth.TOTP(sec, time.Now().Unix()+off, 6)}}
	for k, x := range extra {
		v[k] = x
	}
	return v
}

// There is no mode wall: a system can be updated as soon as a login is typed. The only switch left is
// the lock to Notify only, which needs nothing but the session, and which erases what a higher level
// had allowed.
func TestNotifyOnlyLockReplacesTheModeWall(t *testing.T) {
	h := newHarness(t)
	h.login()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy"})
	tok := h.csrf("/systems")
	if tg, _ := h.st.Target(id); tg.NotifyOnly() || tg.Mode() != jobs.TrustManual {
		t.Fatalf("a new system must be updatable without choosing a mode, got %s", tg.Mode())
	}
	path := "/systems/" + itoa(id) + "/lock"
	h.st.SetCred(sched.SSHCredKey(id), "sealed")
	if c, _, _ := h.post(path, url.Values{"csrf": {tok}, "on": {"1"}}); c != 303 {
		t.Fatalf("lock: %d", c)
	}
	if tg, _ := h.st.Target(id); !tg.NotifyOnly() {
		t.Fatal("lock not saved")
	}
	if h.st.Cred(sched.SSHCredKey(id)) != "" {
		t.Fatal("locking must erase the stored login")
	}
	// a locked system is left out of an update, with the reason
	_, body, _ := h.post("/systems/"+itoa(id)+"/update", url.Values{"csrf": {tok}, "item": {"c:web"}})
	if !strings.Contains(body, "locked to Notify only") {
		t.Fatalf("a locked system must say why it is left out: %.300s", body)
	}
	if c, _, _ := h.post(path, url.Values{"csrf": {tok}}); c != 303 {
		t.Fatalf("unlock: %d", c)
	}
	if tg, _ := h.st.Target(id); tg.NotifyOnly() {
		t.Fatal("unlock not saved")
	}
	if c, _, _ := h.post(path, url.Values{"on": {"1"}}); c != 403 {
		t.Fatalf("no CSRF: %d", c)
	}
	for _, gone := range []string{"/systems/" + itoa(id) + "/mode"} {
		if c, _, _ := h.post(gone, url.Values{"csrf": {tok}, "mode": {"armed"}}); c == 303 || c == 200 {
			t.Errorf("%s must not exist any more: %d", gone, c)
		}
	}
	a := h.auditLog()
	if !strings.Contains(a, "notify-only") {
		t.Fatal("the lock must be audited")
	}
}

func TestContainerPolicyDefaultsAndAutoNeedsStepUp(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	h.askAll()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy"})
	if p := h.st.ContainerPolicy(id, "db", "postgres:16"); p != jobs.PolicyNever {
		t.Fatalf("databases default to never, got %s", p)
	}
	if p := h.st.ContainerPolicy(id, "web", "nginx"); p != jobs.PolicyManual {
		t.Fatalf("apps default to manual, got %s", p)
	}
	tok := h.csrf("/systems")
	path := "/systems/" + itoa(id) + "/policy"
	f := func(extra url.Values) url.Values {
		v := url.Values{"csrf": {tok}, "confirm": {"1"}, "item": {"c:web"}}
		for k, x := range extra {
			v[k] = x
		}
		return v
	}
	if c, _, _ := h.post(path, f(url.Values{"policy": {"auto"}})); c != 401 {
		t.Fatalf("auto without step-up: %d", c)
	}
	if c, _, _ := h.post(path, f(url.Values{"policy": {"never"}})); c != 303 {
		t.Fatalf("never: %d", c)
	}
	if p := h.st.ContainerPolicy(id, "web", "nginx"); p != jobs.PolicyNever {
		t.Fatalf("never not saved: %s", p)
	}
	if c, _, _ := h.post(path, h.stepVals(sec, tok, 30, url.Values{"policy": {"auto"}, "item": {"c:web"}})); c != 303 {
		t.Fatalf("auto with step-up: %d", c)
	}
	if p := h.st.ContainerPolicy(id, "web", "nginx"); p != jobs.PolicyAuto {
		t.Fatalf("auto not saved: %s", p)
	}
	if c, _, _ := h.post(path, f(url.Values{"policy": {"sometimes"}})); c != 400 {
		t.Fatalf("bad policy: %d", c)
	}
}

const updHostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dkTrHzmpK"

type fakeUpdExec struct {
	mu   *sync.Mutex
	cmds *[]string
	ctrs *[]map[string]any
}

func (e fakeUpdExec) Root(ctx context.Context, cmd string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if strings.Contains(cmd, "'df'") {
		return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 100000000 5000000 95000000 5% /\n", nil
	}
	*e.cmds = append(*e.cmds, cmd)
	if strings.Contains(cmd, "'up'") {
		*e.ctrs = []map[string]any{updCompose("Up 3 seconds (healthy)", "sha256:"+strings.Repeat("b", 64))}
	}
	return "ok\n", nil
}
func (fakeUpdExec) Close() error { return nil }

func updCompose(status, img string) map[string]any {
	return map[string]any{"Id": ctrID, "Names": []string{"/web"}, "Image": "nginx:1.27", "ImageID": img, "State": "running", "Status": status,
		"Labels": map[string]string{"com.docker.compose.project": "stack", "com.docker.compose.service": "web",
			"com.docker.compose.project.working_dir": "/opt/stack", "com.docker.compose.project.config_files": "/opt/stack/compose.yml"}}
}

func TestUpdateNowPreviewThenRunOverSSH(t *testing.T) {
	h := newHarness(t)
	h.login()
	var mu sync.Mutex
	var cmds, dialed, gotPW []string
	ctrs := []map[string]any{updCompose("Up 2 hours", "sha256:"+strings.Repeat("a", 64)),
		{"Id": "fedcba9876543210fedcba9876543210", "Names": []string{"/loose"}, "Image": "alpine", "ImageID": "sha256:c", "State": "running", "Status": "Up", "Labels": map[string]string{}}}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			w.WriteHeader(403)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		dockerAnswer(w, r, ctrs)
	}))
	defer proxy.Close()
	h.srv.Sched.Dial = func(ctx context.Context, addr string, hk ssh.PublicKey, c patch.Cred) (patch.Executor, error) {
		mu.Lock()
		dialed = append(dialed, c.User+"@"+addr)
		gotPW = append(gotPW, string(c.Password))
		mu.Unlock()
		return fakeUpdExec{&mu, &cmds, &ctrs}, nil
	}
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": proxy.URL, "patch_addr": "10.0.0.7", "patch_host_key": updHostKey, "mode": "manual"})
	tok := h.csrf("/systems")
	// a container without compose labels: "update manually", no job
	_, body, _ := h.post("/systems/"+itoa(id)+"/update", url.Values{"csrf": {tok}, "item": {"c:loose"}})
	if !strings.Contains(body, "update manually") {
		t.Fatalf("no-compose container must say update manually: %s", body)
	}
	// compose container: preview first, with the exact commands
	c, _, hdr := h.post("/systems/"+itoa(id)+"/update", url.Values{"csrf": {tok}, "item": {"c:web"}})
	if c != 303 || !strings.HasPrefix(hdr, "/updates/") {
		t.Fatalf("preview redirect %d %q", c, hdr)
	}
	_, page, _ := h.get(hdr)
	for _, want := range []string{"docker compose -p stack --project-directory /opt/stack -f /opt/stack/compose.yml pull web", "up -d web"} {
		if !strings.Contains(page, want) {
			t.Errorf("preview lacks %q", want)
		}
	}
	if len(cmds) != 0 {
		t.Fatal("the preview must not run anything")
	}
	// running needs the SSH login in Manual mode
	if c, _, _ := h.post(hdr+"/run", url.Values{"csrf": {tok}}); c != 400 {
		t.Fatalf("run without a login: %d", c)
	}
	// no password or code is needed for Update now
	c, _, _ = h.post(hdr+"/run", url.Values{"csrf": {tok}, "ssh_user_" + itoa(id): {"lighthouse"}, "ssh_password_" + itoa(id): {" p@ss w0rd/\\\"'%+&;é "}})
	if c != 303 {
		t.Fatalf("run: %d", c)
	}
	var j *jobs.Job
	for i := 0; i < 200; i++ {
		all, _ := h.st.JobsByKind(jobs.KindContainer)
		if len(all) > 0 && all[0].State == jobs.Done {
			j = all[0]
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if j == nil {
		all, _ := h.st.JobsByKind(jobs.KindContainer)
		t.Fatalf("job did not finish: %s %q", all[0].State, all[0].LastMsg)
	}
	mu.Lock()
	nc, nd := len(cmds), append([]string(nil), dialed...)
	mu.Unlock()
	if nc != 2 || len(nd) == 0 || !strings.HasPrefix(nd[0], "lighthouse@10.0.0.7") {
		t.Fatalf("cmds %d dialed %v", nc, nd)
	}
	mu.Lock()
	for _, pw := range gotPW {
		if pw != " p@ss w0rd/\\\"'%+&;é " {
			t.Errorf("the typed password must reach SSH exactly as typed, got %q", pw)
		}
	}
	mu.Unlock()
	if h.srv.Vault.Has(sched.JobKey(j.ID)) {
		t.Error("the typed login must be wiped after the run")
	}
	a := h.auditLog()
	for _, w := range []string{"update-preview", "update-now"} {
		if !strings.Contains(a, w) {
			t.Errorf("audit lacks %s", w)
		}
	}
	// with the MFA toggle on, Update now asks for the password and a code
	h.askFor(askUpdate)
	c2, _, loc := h.post("/systems/"+itoa(id)+"/update", url.Values{"csrf": {tok}, "item": {"c:web"}})
	if c2 != 303 || !strings.HasPrefix(loc, "/updates/") {
		t.Fatalf("second preview: %d %q", c2, loc)
	}
	if c, _, _ := h.post(loc+"/run", url.Values{"csrf": {tok}, "ssh_user_" + itoa(id): {"lighthouse"}, "ssh_password_" + itoa(id): {"pw"}}); c != 401 {
		t.Fatalf("with the MFA toggle on, a run without proof must be refused: %d", c)
	}
}

func TestRegistryLoginStoredEncryptedAndUsed(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	h.askAll()
	tok := h.csrf("/settings")
	add := url.Values{"action": {"registryadd"}, "host": {"https://GHCR.io/"}, "reg_user": {"faith"}, "reg_secret": {"ghp_supersecret"}}
	a := url.Values{"csrf": {tok}}
	for k, v := range add {
		a[k] = v
	}
	if c, _, _ := h.post("/settings", a); c != 401 {
		t.Fatalf("storing a registry login needs the password and a code: %d", c)
	}
	if _, _, ok := h.srv.registryLogin("ghcr.io"); ok {
		t.Fatal("stored without step-up")
	}
	if c, _, _ := h.post("/settings", h.stepVals(sec, tok, 30, add)); c != 303 {
		t.Fatal("store failed")
	}
	u, p, ok := h.srv.registryLogin("ghcr.io")
	if !ok || u != "faith" || p != "ghp_supersecret" {
		t.Fatalf("login %q %q %v", u, p, ok)
	}
	if raw := h.st.Cred(registryKey("ghcr.io")); raw == "" || strings.Contains(raw, "ghp_supersecret") {
		t.Fatal("the token must be stored sealed")
	}
	_, page, _ := h.get("/systems/credentials")
	if !strings.Contains(page, "ghcr.io") || strings.Contains(page, "ghp_supersecret") {
		t.Fatal("the page lists the registry but never the token")
	}
	if u, _, ok := checks.RegistryAuth("ghcr.io"); !ok || u != "faith" {
		t.Fatal("the checks must use the stored login")
	}
	if _, _, ok := checks.RegistryAuth("docker.io"); ok {
		t.Fatal("a login is only for its own registry")
	}
	// removing needs no password
	if c, _, _ := h.post("/settings", url.Values{"csrf": {tok}, "action": {"registrydel"}, "host": {"ghcr.io"}}); c != 303 {
		t.Fatal("remove failed")
	}
	if _, _, ok := h.srv.registryLogin("ghcr.io"); ok {
		t.Fatal("still stored")
	}
	au := h.auditLog()
	if !strings.Contains(au, "registry-login-stored") || !strings.Contains(au, "registry-login-removed") || strings.Contains(au, "ghp_supersecret") {
		t.Fatal("audit")
	}
}

func TestMaintenanceWindowNeedsStepUpAndArmsJobs(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	h.askAll()
	var mu sync.Mutex
	ctrs := []map[string]any{updCompose("Up 2 hours", "sha256:"+strings.Repeat("a", 64))}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		dockerAnswer(w, r, ctrs)
	}))
	defer proxy.Close()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": proxy.URL, "patch_addr": "10.0.0.7", "patch_host_key": updHostKey, "mode": "manual"})
	tok := h.csrf("/systems")
	win := url.Values{"on": {"1"}, "when": {"weekly"}, "day_mon": {"1"}, "day_thu": {"1"}, "start": {"03:30"}, "late": {"10"}, "ctr": {"1"}, "os": {"1"}}
	post := func(v url.Values) int {
		c, _, _ := h.post("/systems/"+itoa(id)+"/window", v)
		return c
	}
	v := url.Values{"csrf": {tok}}
	for k, x := range win {
		v[k] = x
	}
	if c := post(v); c != 400 {
		t.Fatalf("a window runs by itself, so it needs a stored login first: %d", c)
	}
	h.st.SetCred(sched.SSHCredKey(id), h.srv.Box.Seal(sched.EncodeCred(patch.Cred{User: "lh", Password: []byte("pw")}), store.CredAAD(sched.SSHCredKey(id))))
	if c := post(v); c != 401 {
		t.Fatalf("saving a window needs the password and a code: %d", c)
	}
	if got, _ := h.st.Target(id); got.Config["win_on"] != "" {
		t.Fatal("saved without step-up")
	}
	sv := h.stepVals(sec, tok, 30, win)
	if c := post(sv); c != 303 {
		t.Fatalf("save: %d", c)
	}
	if got, _ := h.st.Target(id); got.Mode() != jobs.TrustScheduled {
		t.Fatalf("saving a window is the opt-in, nobody picks a mode: %s", got.Mode())
	}
	js, _ := h.st.ActiveJobs()
	var os_, ctr int
	for _, j := range js {
		if j.Kind == jobs.KindOS && j.State == jobs.Armed {
			os_++
		}
		if j.Kind == jobs.KindContainer {
			ctr++
		}
	}
	if os_ != 1 || ctr != 0 {
		t.Fatalf("only the OS job is armed while the container policy is Manual: os=%d ctr=%d", os_, ctr)
	}
	// setting the container to Auto needs step-up and arms its job in the window
	if c, _, _ := h.post("/systems/"+itoa(id)+"/policy", h.stepVals(sec, tok, 30, url.Values{"policy": {"auto"}, "item": {"c:web"}})); c != 303 {
		t.Fatalf("policy: %d", c)
	}
	js, _ = h.st.ActiveJobs()
	ctr = 0
	for _, j := range js {
		if j.Kind == jobs.KindContainer && j.State == jobs.Armed && j.Subject == "web" {
			ctr++
		}
	}
	if ctr != 1 {
		t.Fatalf("the Auto container must be in the window: %d", ctr)
	}
	// switching the window off needs no password and removes every job
	if c := post(url.Values{"csrf": {tok}, "when": {"weekly"}}); c != 303 {
		t.Fatalf("off: %d", c)
	}
	if js, _ = h.st.ActiveJobs(); len(js) != 0 {
		t.Fatalf("jobs left after switching the window off: %d", len(js))
	}
	a := h.auditLog()
	for _, w := range []string{"window-saved", "window-off", "policy-change"} {
		if !strings.Contains(a, w) {
			t.Errorf("audit lacks %s", w)
		}
	}
	if _, page, _ := h.get("/systems/" + itoa(id) + "/updates"); !strings.Contains(page, "Automatic updates") {
		t.Error("the update settings page must show the automatic updates")
	}
}

func TestAppFollowsItsContainer(t *testing.T) {
	c := func(item int64, name, image string) sysRow {
		return sysRow{Kind: "container", HostID: 1, ItemID: item, Name: name, Sub: image}
	}
	gs := []sysGroup{{Host: sysRow{Kind: "host", HostID: 1, ItemID: 9, Name: "vm"}, Children: []sysRow{c(2, "exporter", "x/plex-exporter:1"), c(3, "plex", "plexinc/pms:1"), c(4, "photos", "ghcr.io/x/immich:1")}}}
	for _, x := range []struct {
		a    App
		want string
	}{{App{System: 1, Container: "Plex"}, "plex"}, {App{System: 1, Container: "immich"}, "photos"}, {App{System: 1, Container: "grafana"}, ""}, {App{System: 1}, "vm"},
		{App{Item: 4, System: 1}, "photos"}, {App{Item: 77, System: 1}, ""}, {App{System: 2, Container: "plex"}, ""}, {App{}, ""}} {
		got := ""
		if r := rowOf(x.a, gs); r != nil {
			got = r.Name
		}
		if got != x.want {
			t.Errorf("%+v follows %q, want %q", x.a, got, x.want)
		}
	}
}

func TestSystemsPageHasNoUpdateControlsAndPatchingTabHasThem(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy"})
	_, body, _ := h.get("/systems")
	for _, bad := range []string{`action="/systems/apply"`, "Update now", "updmodal", `/mode"`, "Update mode"} {
		if strings.Contains(body, bad) {
			t.Errorf("the Systems page must not carry update controls: found %q", bad)
		}
	}
	_, body, _ = h.get("/automation?view=updates")
	if strings.Contains(body, `/mode"`) || strings.Contains(body, "Set mode") || strings.Contains(body, "<th>Mode</th>") {
		t.Error("the Patching & updates view must have no Mode column or Set mode control")
	}
	if !strings.Contains(body, ">Update</button>") {
		t.Error("the Updates tab lacks the Update button")
	}
}

func TestContainerSwitchesMapToThePolicyAndOnlyTheWindowNeedsACode(t *testing.T) {
	h, tok, sec := listHarnessSec(t)
	h.askAll()
	ts, _ := h.st.Targets()
	id := ts[0].ID
	post := func(extra url.Values) int {
		v := url.Values{"csrf": {tok}, "item": {"c:web"}, "allow_set": {"1"}, "confirm": {"1"}}
		for k, x := range extra {
			v[k] = x
		}
		c, _, _ := h.post("/systems/"+itoa(id)+"/policy", v)
		return c
	}
	pol := func() string { return string(h.st.ContainerPolicy(id, "web", "")) }
	// off: Lighthouse will not update it
	if c := post(nil); c != 303 || pol() != "never" {
		t.Fatalf("allow off: %d %s", c, pol())
	}
	// allowed, not in the window: no password or code needed
	if c := post(url.Values{"allow": {"1"}}); c != 303 || pol() != "manual" {
		t.Fatalf("allow on: %d %s", c, pol())
	}
	// in the window by itself: refused without the code, accepted with it
	if c := post(url.Values{"allow": {"1"}, "window": {"1"}}); c == 303 || pol() == "auto" {
		t.Fatalf("the window switch must ask for a password and code: %d %s", c, pol())
	}
	if c := post(h.stepVals(sec, tok, 30, url.Values{"allow": {"1"}, "window": {"1"}, "item": {"c:web"}, "allow_set": {"1"}, "confirm": {"1"}})); c != 303 || pol() != "auto" {
		t.Fatalf("window on: %d %s", c, pol())
	}
	// the old three-way choice and mode names are gone from the page
	_, page, _ := h.get("/systems/" + itoa(id) + "/updates")
	if strings.Contains(page, `<option value="manual"`) || strings.Contains(page, ">Armed<") || strings.Contains(page, "Scheduled mode") {
		t.Fatal("the page must not show the old modes or the Auto, Manual, Never choice")
	}
}

// An Update button with nothing chosen never ends in a silent redirect: the dialog says what is missing.
func TestUpdateWithNothingTickedExplainsItself(t *testing.T) {
	h := newHarness(t)
	h.login()
	tok := h.csrf("/systems")
	for _, c := range []struct {
		path string
		v    url.Values
	}{
		{"/systems/apply", url.Values{"csrf": {tok}, "op": {"update"}, "next": {"/automation"}}},
	} {
		code, body, _ := h.post(c.path, c.v)
		if code != 200 || !strings.Contains(body, "Nothing is ticked") {
			t.Fatalf("%s: want the dialog with a reason, got %d %.200s", c.path, code, body)
		}
	}
	code, body, _ := h.get("/updates/start")
	if code != 200 || !strings.Contains(body, "Nothing is ticked") {
		t.Fatalf("start without a row: %d %.200s", code, body)
	}
}

// The dialog says how many of the picked rows it covers, and why the others were left out.
func TestUpdateDialogSaysUpdatingNofM(t *testing.T) {
	h := newHarness(t)
	h.login()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy", "mode": "notify"})
	tok := h.csrf("/systems")
	_, body, _ := h.post("/systems/apply", url.Values{"csrf": {tok}, "op": {"update"}, "sel": {itoa(id)}})
	if !strings.Contains(body, "locked to Notify only") || !strings.Contains(body, "Updating 0 of 1") {
		t.Fatalf("locked system must be listed as left out: %.300s", body)
	}
}

// Update all pending lists, as left out with a link, every system the Overview counts that the dialog
// cannot install itself, so the widget and the dialog agree.
func TestUpdatePendingNamesWhatItLeavesOut(t *testing.T) {
	h := newHarness(t)
	h.login()
	id, _ := h.st.CreateTarget("NAS", "truenas", map[string]string{"host": "10.0.0.2"})
	h.st.SaveResult(id, checks.Result{Checked: time.Now(), Pending: []string{"TrueNAS 24.10.1"}})
	tok := h.csrf("/")
	_, body, _ := h.post("/updates/pending", url.Values{"csrf": {tok}})
	if !strings.Contains(body, "Updating 0 of 1") || !strings.Contains(body, "NAS") || !strings.Contains(body, "its own page") || !strings.Contains(body, "/systems/"+itoa(id)) {
		t.Fatalf("the left-out system must be named with a reason and a link: %s", body[strings.Index(body, "<main"):])
	}
}

// The page tells the person to save the gate script, so the script has to be on it.
func TestUpdateSettingsShowTheGateScript(t *testing.T) {
	h := newHarness(t)
	h.login()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy"})
	_, body, _ := h.get("/systems/" + itoa(id) + "/updates")
	if !strings.Contains(body, updater.GatePath+" (root:root, mode 0755)") || !strings.Contains(body, "SSH_ORIGINAL_COMMAND") {
		t.Error("the gate script is not shown")
	}
}

// dockerAnswer plays the Docker API: a list of containers, and images without labels.
func dockerAnswer(w http.ResponseWriter, r *http.Request, list any) {
	if strings.HasPrefix(r.URL.Path, "/images/") {
		w.Write([]byte(`{}`))
		return
	}
	json.NewEncoder(w).Encode(list)
}
