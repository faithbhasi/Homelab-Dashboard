package sched

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

func TestNextDue(t *testing.T) {
	loc := time.UTC
	sun := time.Date(2026, 12, 20, 2, 0, 0, 0, loc) // a Sunday
	if got := NextDue(sun, 1<<0, "03:00"); !got.Equal(time.Date(2026, 12, 20, 3, 0, 0, 0, loc)) {
		t.Errorf("same day later: %v", got)
	}
	if got := NextDue(sun, 1<<0, "01:00"); !got.Equal(time.Date(2026, 12, 27, 1, 0, 0, 0, loc)) {
		t.Errorf("same day passed goes to next week: %v", got)
	}
	if got := NextDue(sun, 1<<3|1<<5, "09:30"); !got.Equal(time.Date(2026, 12, 23, 9, 30, 0, 0, loc)) {
		t.Errorf("wed: %v", got)
	}
	if !NextDue(sun, 0, "03:00").IsZero() {
		t.Error("no days means never")
	}
}

type env struct {
	s     *Scheduler
	st    *store.Store
	now   time.Time
	mu    sync.Mutex
	posts []string
	state string
}

func setup(t *testing.T) *env {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	box, _, _ := secrets.OpenBox(dir)
	e := &env{st: st, now: time.Date(2026, 12, 20, 3, 0, 5, 0, time.UTC), state: "running"}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if r.Method == "POST" {
			e.posts = append(e.posts, r.URL.Path)
			w.WriteHeader(204)
			return
		}
		w.Write([]byte(`[{"Id":"0123456789abcdef0123456789abcdef","Names":["/web"],"Image":"nginx","State":"` + e.state + `","Status":"x"}]`))
	}))
	t.Cleanup(proxy.Close)
	t.Cleanup(func() { st.Close() })
	e.s = New(st, box, secrets.NewVault())
	e.s.Now = func() time.Time { return e.now }
	id, _ := st.CreateTarget("VM", "docker", map[string]string{"url": proxy.URL, "control": "1"})
	_ = id
	return e
}

func (e *env) add(t *testing.T, action string) int64 {
	ts, _ := e.st.Targets()
	id, err := e.st.CreateTask(&store.Task{Name: "n", Kind: "docker", TargetID: ts[0].ID, Subject: "web", Label: "VM/web " + action,
		Action: action, When: jobs.When{Mode: jobs.ModeWindow, Days: 1, Start: "03:00"}, Next: time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	e.st.ProveTask(id, "tester", true)
	return id
}

func TestDockerTaskRunsAndReschedules(t *testing.T) {
	e := setup(t)
	id := e.add(t, "restart")
	e.s.Tick(context.Background())
	if len(e.posts) != 1 || !strings.HasSuffix(e.posts[0], "/restart") {
		t.Fatalf("posts: %v", e.posts)
	}
	tk, _ := e.st.Task(id)
	if !tk.LastOK || !tk.Next.Equal(time.Date(2026, 12, 27, 3, 0, 0, 0, time.UTC)) {
		t.Fatalf("task after run: %+v", tk)
	}
	e.s.Tick(context.Background()) // not due again
	if len(e.posts) != 1 {
		t.Fatal("ran twice")
	}
}

func TestLateTaskIsSkipped(t *testing.T) {
	e := setup(t)
	id := e.add(t, "restart")
	e.now = e.now.Add(2 * time.Hour)
	e.s.Tick(context.Background())
	if len(e.posts) != 0 {
		t.Fatal("a task two hours late must not run")
	}
	tk, _ := e.st.Task(id)
	if tk.LastOK || !strings.Contains(tk.LastMsg, "skipped") || !tk.Next.After(e.now) {
		t.Fatalf("%+v", tk)
	}
}

func TestOptInOffAndPausedAndIdempotent(t *testing.T) {
	e := setup(t)
	ts, _ := e.st.Targets()
	e.add(t, "start") // container already running: nothing to do
	e.s.Tick(context.Background())
	if len(e.posts) != 0 {
		t.Fatalf("start of a running container sent %v", e.posts)
	}
	// the opt-in being switched off blocks the task
	id := e.add(t, "restart")
	e.st.UpdateTarget(ts[0].ID, "VM", map[string]string{"url": ts[0].Config["url"]})
	e.now = e.now.Add(7 * 24 * time.Hour)
	e.st.SetTaskEnabled(id, true, e.now.Add(-time.Minute))
	e.s.Tick(context.Background())
	tk, _ := e.st.Task(id)
	if len(e.posts) != 0 || tk.LastOK || !strings.Contains(tk.LastMsg, "switched off") {
		t.Fatalf("opt-in off: %v %+v", e.posts, tk)
	}
	// a paused task never runs
	e.st.SetTaskEnabled(id, false, time.Time{})
	e.s.Tick(context.Background())
	if len(e.posts) != 0 {
		t.Fatal("paused task ran")
	}
}

func TestSelfAndProxyAreRefused(t *testing.T) {
	if !checks.IsProxy(checks.Container{Name: "docker-proxy"}) || !checks.IsSelf(checks.Container{Name: "lighthouse"}) {
		t.Fatal("guards moved wrongly")
	}
}

func TestGuestTaskNeedsArmedCredential(t *testing.T) {
	e := setup(t)
	var posts, auths []string
	pve := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts = append(posts, r.URL.Path)
			auths = append(auths, r.Header.Get("Authorization"))
			w.Write([]byte(`{"data":"UPID"}`))
			return
		}
		w.Write([]byte(`{"data":[{"type":"qemu","name":"web","node":"pve1","vmid":100,"status":"running"}]}`))
	}))
	defer pve.Close()
	box, _, _ := secrets.OpenBox(t.TempDir())
	e.s.Box = box
	id, _ := e.st.CreateTarget("Rack", "proxmox", map[string]string{"url": pve.URL, "token_id": "ro@pve!m", "control": "1"})
	tg, _ := e.st.Target(id)
	e.st.SetTargetSecret(id, box.Seal([]byte("read only secret read only secret"), tg.AAD()))
	tid, _ := e.st.CreateTask(&store.Task{Name: "g", Kind: "guest", TargetID: id, Node: "pve1", CType: "qemu", Subject: "100", Label: "Rack/web reboot",
		Action: "reboot", When: jobs.When{Mode: jobs.ModeWindow, Days: 1, Start: "03:00"}, Next: time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)})
	e.st.ProveTask(tid, "tester", true)
	e.s.Tick(context.Background())
	tk, _ := e.st.Task(tid)
	if len(posts) != 0 || tk.LastOK || !strings.Contains(tk.LastMsg, "Arm the task again") {
		t.Fatalf("unarmed: %v %+v", posts, tk)
	}
	e.s.Vault.Put(VaultKey(tid), []byte("admin@pve!power\ntyped secret"), time.Hour)
	e.now = e.now.Add(7 * 24 * time.Hour)
	e.st.SetTaskEnabled(tid, true, e.now.Add(-time.Second))
	e.s.Tick(context.Background())
	if len(posts) != 1 || posts[0] != "/api2/json/nodes/pve1/qemu/100/status/reboot" || auths[0] != "PVEAPIToken=admin@pve!power=typed secret" {
		t.Fatalf("armed: %v %v", posts, auths)
	}
}

func TestStoredCredentialSurvivesRestartOnlyWhenSwitchedOn(t *testing.T) {
	e := setup(t)
	var posts, auths []string
	pve := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts = append(posts, r.URL.Path)
			auths = append(auths, r.Header.Get("Authorization"))
			w.Write([]byte(`{"data":"UPID"}`))
			return
		}
		w.Write([]byte(`{"data":[{"type":"qemu","name":"web","node":"pve1","vmid":100,"status":"running"}]}`))
	}))
	defer pve.Close()
	box, _, _ := secrets.OpenBox(t.TempDir())
	e.s.Box = box
	id, _ := e.st.CreateTarget("Rack", "proxmox", map[string]string{"url": pve.URL, "token_id": "ro@pve!m", "control": "1"})
	tg, _ := e.st.Target(id)
	e.st.SetTargetSecret(id, box.Seal([]byte("read only secret read only secret"), tg.AAD()))
	tid, _ := e.st.CreateTask(&store.Task{Name: "g", Kind: "guest", TargetID: id, Node: "pve1", CType: "qemu", Subject: "100", Label: "Rack/web reboot",
		Action: "reboot", When: jobs.When{Mode: jobs.ModeWindow, Days: 1, Start: "03:00"}, Next: time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)})
	e.st.ProveTask(tid, "tester", true)
	// vault empty, as after a restart: without a saved copy the task cannot run
	e.s.Tick(context.Background())
	if len(posts) != 0 {
		t.Fatal("it ran without a credential")
	}
	e.st.SetTaskCred(tid, box.Seal([]byte("admin@pve!power\nstored secret"), store.TaskCredAAD(tid)))
	e.now = e.now.Add(7 * 24 * time.Hour)
	e.st.SetTaskEnabled(tid, true, e.now.Add(-time.Second))
	e.s.Tick(context.Background())
	if len(posts) != 1 || auths[0] != "PVEAPIToken=admin@pve!power=stored secret" {
		t.Fatalf("stored: %v %v", posts, auths)
	}
}

func TestPowerJobWithoutProofIsNotRunByTheClock(t *testing.T) {
	e := setup(t)
	ts, _ := e.st.Targets()
	id, _ := e.st.CreateTask(&store.Task{Name: "n", Kind: "docker", TargetID: ts[0].ID, Subject: "web", Label: "VM/web restart",
		Action: "restart", When: jobs.When{Mode: jobs.ModeWindow, Days: 1, Start: "03:00"}, Next: time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)})
	e.s.Tick(context.Background())
	tk, _ := e.st.Task(id)
	if len(e.posts) != 0 || tk.LastOK || !strings.Contains(tk.LastMsg, "no record of who") {
		t.Fatalf("an unproven restart must not run: %v %+v", e.posts, tk)
	}
	// starting needs no proof
	sid, _ := e.st.CreateTask(&store.Task{Name: "s", Kind: "docker", TargetID: ts[0].ID, Subject: "web", Label: "VM/web start",
		Action: "start", When: jobs.When{Mode: jobs.ModeWindow, Days: 1, Start: "03:00"}, Next: time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)})
	j, _ := e.st.Job(sid)
	if j.NeedsPowerProof() {
		t.Fatal("start needs no proof")
	}
}
