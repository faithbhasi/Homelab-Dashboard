package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
)

func TestScheduleTasks(t *testing.T) {
	h := newHarness(t)
	sec, _ := h.setupAdmin()
	h.askAll()
	tok := h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.signIn(sec, 30)
	u, _ := h.st.UserByName("admin")

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"Id":"` + ctrID + `","Names":["/web"],"Image":"nginx","State":"running","Status":"Up"}]`))
	}))
	defer proxy.Close()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": proxy.URL})
	tok = h.csrf("/automation")
	send := func(path string, extra url.Values) int {
		v := url.Values{"csrf": {tok}, "password": {goodPW}, "code": {auth.TOTP(sec, time.Now().Unix(), 6)},
			"name": {"Weekly web"}, "subject": {"d|" + itoa(id) + "|web"}, "action": {"restart"}, "repeat": {"weekly"}, "day": {"0"}, "time": {"03:00"}}
		for k, x := range extra {
			v[k] = x
		}
		h.st.SetUserTOTPStep(u.ID, 0)
		c, _, _ := h.post(path, v)
		return c
	}
	if c := send("/schedules", nil); c != 403 {
		t.Fatalf("opt-in off must refuse, got %d", c)
	}
	h.st.UpdateTarget(id, "VM", map[string]string{"url": proxy.URL, "control": "1"})
	if _, body, _ := h.get("/automation/new?what=power"); !strings.Contains(body, "web") {
		t.Fatal("container not offered")
	}
	for name, extra := range map[string]url.Values{
		"wrong password": {"password": {"wrong password wrong password"}},
		"no days":        {"day": {}},
		"bad time":       {"time": {"25:99"}},
		"bad action":     {"action": {"destroy"}},
		"guest action":   {"action": {"reboot"}},
	} {
		if c := send("/schedules", extra); c < 400 {
			t.Errorf("%s accepted: %d", name, c)
		}
	}
	if ts, _ := h.st.Tasks(); len(ts) != 0 {
		t.Fatalf("a bad request created a task: %d", len(ts))
	}
	if c := send("/schedules", nil); c != 303 {
		t.Fatalf("create: %d", c)
	}
	ts, _ := h.st.Tasks()
	if len(ts) != 1 || ts[0].Next.IsZero() || ts[0].Kind != "docker" {
		t.Fatalf("tasks: %+v", ts)
	}
	tid := itoa(ts[0].ID)
	if c := send("/schedules/"+tid+"/pause", nil); c != 303 {
		t.Fatalf("pause: %d", c)
	}
	if got, _ := h.st.Task(ts[0].ID); got.Enabled {
		t.Fatal("not paused")
	}
	if c := send("/schedules/"+tid+"/resume", nil); c != 303 {
		t.Fatalf("resume: %d", c)
	}
	if c := send("/schedules/"+tid+"/delete", nil); c != 303 {
		t.Fatalf("delete: %d", c)
	}
	if ts, _ := h.st.Tasks(); len(ts) != 0 {
		t.Fatal("not deleted")
	}

	// a Proxmox task needs the typed token, which goes to memory only
	pve := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":[{"type":"lxc","name":"dns","node":"pve1","vmid":101,"status":"running"}]}`))
	}))
	defer pve.Close()
	pid, _ := h.st.CreateTarget("Rack", "proxmox", map[string]string{"url": pve.URL, "node": "pve1", "token_id": "ro@pve!m", "control": "1"})
	tg, _ := h.st.Target(pid)
	h.st.SetTargetSecret(pid, h.box.Seal([]byte("read only token secret value 123"), tg.AAD()))
	g := url.Values{"subject": {"g|" + itoa(pid) + "|pve1|lxc|101"}, "action": {"reboot"}}
	if c := send("/schedules", g); c != 400 {
		t.Fatalf("missing token: %d", c)
	}
	// the default keeps nothing on disk; switching storage on needs the password and a code
	if c := send("/schedules/storage", url.Values{"store": {"on"}, "password": {"wrong password wrong password"}}); c != 401 {
		t.Fatalf("storage on with a wrong password: %d", c)
	}
	if h.st.Setting("task_cred_store", "0") != "0" {
		t.Fatal("storage switched on without confirmation")
	}
	g.Set("token_id", "admin@pve!power")
	g.Set("token_secret", "typed secret")
	if c := send("/schedules", g); c != 303 {
		t.Fatalf("guest create: %d", c)
	}
	ts, _ = h.st.Tasks()
	if len(ts) != 1 || ts[0].Label != "Restart dns on Rack" || !h.srv.Vault.Has(sched.VaultKey(ts[0].ID)) {
		t.Fatalf("guest task: %+v", ts)
	}
	if h.st.TaskCred(ts[0].ID) != "" {
		t.Fatal("a credential was stored although nobody ticked Save this login")
	}
	g.Set("remember", "1")
	if c := send("/schedules", g); c != 303 {
		t.Fatalf("guest create with Save this login: %d", c)
	}
	ts, _ = h.st.Tasks()
	if sealed := h.st.TaskCred(ts[1].ID); sealed == "" || strings.Contains(sealed, "typed secret") {
		t.Fatal("Save this login must keep a sealed copy")
	}
	send("/schedules/"+itoa(ts[1].ID)+"/delete", nil)
	if c := send("/schedules/storage", url.Values{"store": {"on"}}); c != 303 || h.st.Setting("task_cred_store", "0") != "1" {
		t.Fatalf("storage on: %d", c)
	}
	if c := send("/schedules/"+itoa(ts[0].ID)+"/arm", url.Values{"token_id": {"admin@pve!power"}, "token_secret": {"typed secret"}}); c != 303 {
		t.Fatalf("arm: %d", c)
	}
	sealed := h.st.TaskCred(ts[0].ID)
	if sealed == "" || strings.Contains(sealed, "typed secret") {
		t.Fatal("credential not stored sealed")
	}
	if c := send("/schedules/storage", url.Values{"store": {"off"}}); c != 303 || h.st.TaskCred(ts[0].ID) != "" || h.st.Setting("task_cred_store", "0") != "0" {
		t.Fatal("switching back must erase every stored token")
	}
	_, body, _ := h.get("/settings/audit")
	if !strings.Contains(body, "task-create") || strings.Contains(body, "typed secret") {
		t.Error("audit wrong or leaks the token")
	}
	if c := send("/schedules/"+itoa(ts[0].ID)+"/delete", nil); c != 303 || h.srv.Vault.Has(sched.VaultKey(ts[0].ID)) {
		t.Fatal("deleting a task must wipe its credential")
	}
}
