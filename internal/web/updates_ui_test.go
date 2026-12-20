package web

import (
	"context"
	"encoding/json"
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

func TestModeChangeShowsThenSavesAndAuditsStepUpOnlyWhenArming(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy"})
	tok := h.csrf("/systems")
	path := "/systems/" + itoa(id) + "/mode"
	tg, _ := h.st.Target(id)
	if tg.Mode() != jobs.TrustNotify {
		t.Fatalf("default mode %s", tg.Mode())
	}
	// first press: shows exactly what the mode allows, saves nothing
	c, body, _ := h.post(path, url.Values{"csrf": {tok}, "mode": {"manual"}})
	if c != 200 || !strings.Contains(body, "Manual") || !strings.Contains(body, "Switch to Manual") {
		t.Fatalf("preview %d", c)
	}
	if tg, _ = h.st.Target(id); tg.Mode() != jobs.TrustNotify {
		t.Fatal("saved without confirming")
	}
	// Manual needs no password or code
	if c, _, _ := h.post(path, url.Values{"csrf": {tok}, "mode": {"manual"}, "confirm": {"1"}}); c != 303 {
		t.Fatalf("manual: %d", c)
	}
	if tg, _ = h.st.Target(id); tg.Mode() != jobs.TrustManual {
		t.Fatal("manual not saved")
	}
	// Armed and Scheduled need both, and nothing changes without them
	for _, m := range []string{"armed", "scheduled"} {
		if c, _, _ := h.post(path, url.Values{"csrf": {tok}, "mode": {m}, "confirm": {"1"}}); c != 401 {
			t.Fatalf("%s without a password: %d", m, c)
		}
		if tg, _ = h.st.Target(id); tg.Mode() != jobs.TrustManual {
			t.Fatalf("%s saved without step-up", m)
		}
	}
	if c, _, _ := h.post(path, h.stepVals(sec, tok, 30, url.Values{"mode": {"armed"}})); c != 303 {
		t.Fatalf("armed with step-up: %d", c)
	}
	if tg, _ = h.st.Target(id); tg.Mode() != jobs.TrustArmed {
		t.Fatal("armed not saved")
	}
	// back down to Notify only: no password
	if c, _, _ := h.post(path, url.Values{"csrf": {tok}, "mode": {"notify"}, "confirm": {"1"}}); c != 303 {
		t.Fatalf("notify: %d", c)
	}
	if c, _, _ := h.post(path, url.Values{"csrf": {tok}, "mode": {"root"}}); c != 400 {
		t.Fatalf("bad mode: %d", c)
	}
	if c, _, _ := h.post(path, url.Values{"mode": {"manual"}, "confirm": {"1"}}); c != 403 {
		t.Fatalf("no CSRF: %d", c)
	}
	_, a, _ := h.get("/settings/audit")
	if !strings.Contains(a, "mode-change") {
		t.Fatal("mode changes must be audited")
	}
}

func TestContainerPolicyDefaultsAndAutoNeedsStepUp(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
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

func TestApplyToSelectedModes(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	a, _ := h.st.CreateTarget("A", "docker", map[string]string{"url": "http://a"})
	b, _ := h.st.CreateTarget("B", "docker", map[string]string{"url": "http://b"})
	tok := h.csrf("/systems")
	base := url.Values{"csrf": {tok}, "op": {"mode"}, "mode": {"manual"}, "sel": {itoa(a), itoa(b)}}
	if c, body, _ := h.post("/systems/apply", base); c != 200 || !strings.Contains(body, "A (") || !strings.Contains(body, "B (") {
		t.Fatalf("apply preview: %d", c)
	}
	base.Set("confirm", "1")
	if c, _, _ := h.post("/systems/apply", base); c != 303 {
		t.Fatalf("apply: %d", c)
	}
	for _, id := range []int64{a, b} {
		if tg, _ := h.st.Target(id); tg.Mode() != jobs.TrustManual {
			t.Fatalf("%d not changed", id)
		}
	}
	armed := h.stepVals(sec, tok, 30, url.Values{"op": {"mode"}, "mode": {"scheduled"}, "sel": {itoa(a), itoa(b)}})
	armed.Set("password", "wrong")
	if c, _, _ := h.post("/systems/apply", armed); c != 401 {
		t.Fatalf("scheduling with a wrong password: %d", c)
	}
	if tg, _ := h.st.Target(a); tg.Mode() != jobs.TrustManual {
		t.Fatal("changed despite bad password")
	}
}

func TestUpdateNowMFAToggle(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	tok := h.csrf("/settings")
	if h.st.Setting(SettingMFAUpdateNow, "0") != "0" {
		t.Fatal("must be off by default")
	}
	if c, _, _ := h.post("/settings", url.Values{"csrf": {tok}, "action": {"updatemfa"}, "mfa": {"1"}}); c != 303 {
		t.Fatalf("turn on: %d", c)
	}
	if h.st.Setting(SettingMFAUpdateNow, "0") != "1" {
		t.Fatal("not on")
	}
	// turning it off is loosening protection: it needs the password and a code
	if c, _, _ := h.post("/settings", url.Values{"csrf": {tok}, "action": {"updatemfa"}}); c != 401 {
		t.Fatalf("turn off without step-up: %d", c)
	}
	if c, _, _ := h.post("/settings", h.stepVals(sec, tok, 30, url.Values{"action": {"updatemfa"}})); c != 303 {
		t.Fatalf("turn off: %d", c)
	}
	if h.st.Setting(SettingMFAUpdateNow, "0") != "0" {
		t.Fatal("not off")
	}
	_, a, _ := h.get("/settings/audit")
	if !strings.Contains(a, "update-now-mfa") {
		t.Fatal("audit")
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
		json.NewEncoder(w).Encode(ctrs)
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
	_, a, _ := h.get("/settings/audit")
	for _, w := range []string{"update-preview", "update-now"} {
		if !strings.Contains(a, w) {
			t.Errorf("audit lacks %s", w)
		}
	}
	// with the MFA toggle on, Update now asks for the password and a code
	h.st.SetSetting(SettingMFAUpdateNow, "1")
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
	_, page, _ := h.get("/settings")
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
	_, au, _ := h.get("/settings/audit")
	if !strings.Contains(au, "registry-login-stored") || !strings.Contains(au, "registry-login-removed") || strings.Contains(au, "ghp_supersecret") {
		t.Fatal("audit")
	}
}

func TestMaintenanceWindowNeedsStepUpAndArmsJobs(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	var mu sync.Mutex
	ctrs := []map[string]any{updCompose("Up 2 hours", "sha256:"+strings.Repeat("a", 64))}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		json.NewEncoder(w).Encode(ctrs)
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
		t.Fatalf("a window needs the Scheduled mode first: %d", c)
	}
	h.st.SetMode(id, jobs.TrustScheduled)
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
	_, a, _ := h.get("/settings/audit")
	for _, w := range []string{"window-saved", "window-off", "policy-change"} {
		if !strings.Contains(a, w) {
			t.Errorf("audit lacks %s", w)
		}
	}
	if _, page, _ := h.get("/systems/" + itoa(id) + "/updates"); !strings.Contains(page, "Maintenance window") {
		t.Error("the update settings page must show the window")
	}
}

func TestAppBadgeFollowsItsContainer(t *testing.T) {
	r := &store.ResultRow{Pending: []string{"nginx: new digest", "ghcr.io/x/immich: new tag"}}
	for ctr, want := range map[string]int{"nginx": 1, "immich": 1, "grafana": 0, "": 0} {
		if got := appPending(ctr, r); got != want {
			t.Errorf("%q: %d want %d", ctr, got, want)
		}
	}
	if appPending("nginx", nil) != 0 {
		t.Error("no result, no badge")
	}
}

func TestSystemsDrawerOffersUpdateNowAndPatchingTabLists(t *testing.T) {
	h := newHarness(t)
	h.login()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy"})
	_, body, _ := h.get("/systems")
	if !strings.Contains(body, `action="/systems/apply"`) || !strings.Contains(body, "Update now") || !strings.Contains(body, "/systems/"+itoa(id)+"/updates") {
		t.Error("the Systems drawer must offer Update now and its update settings")
	}
	_, body, _ = h.get("/automation?view=updates")
	if !strings.Contains(body, "Update now") {
		t.Error("the Patching & updates view must offer Update now")
	}
}

func TestUpdateModalOnSystemsPageAndPreviewIsASheet(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy"})
	_, body, _ := h.get("/systems")
	for _, want := range []string{`class="modal updmodal"`, "Show the commands", `name="op" value="update"`, "no password or code"} {
		if !strings.Contains(body, want) {
			t.Errorf("update modal lacks %q", want)
		}
	}
	if strings.Contains(body, "style=") {
		t.Error("no inline style")
	}
}

func TestPreviewPrefillsTheSavedSSHUser(t *testing.T) {
	h := newHarness(t)
	h.login()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{updCompose("Up 2 hours", "sha256:"+strings.Repeat("a", 64))})
	}))
	defer proxy.Close()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": proxy.URL, "patch_addr": "10.0.0.7", "patch_host_key": updHostKey, "patch_user": "faith", "mode": "manual"})
	tok := h.csrf("/systems")
	_, _, loc := h.post("/systems/"+itoa(id)+"/update", url.Values{"csrf": {tok}, "item": {"c:web"}})
	if _, page, _ := h.get(loc); !strings.Contains(page, `value="faith"`) || strings.Contains(page, `value="lighthouse"`) {
		t.Fatal("the SSH user must be prefilled from the system's saved user")
	}
	h.st.SetSetting("ssh_user:"+itoa(id), "deploy")
	_, _, loc = h.post("/systems/"+itoa(id)+"/update", url.Values{"csrf": {tok}, "item": {"c:web"}})
	if _, page, _ := h.get(loc); !strings.Contains(page, `value="deploy"`) {
		t.Fatal("the last user used wins")
	}
}
