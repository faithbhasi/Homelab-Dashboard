package sched

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/lighthouse/internal/jobs"
	"github.com/faithbhasi/lighthouse/internal/patch"
	"github.com/faithbhasi/lighthouse/internal/secrets"
	"github.com/faithbhasi/lighthouse/internal/store"
	"github.com/faithbhasi/lighthouse/internal/updater"
)

const testHostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dkTrHzmpK"

// scriptedExec records commands and answers them from a map of substrings.
type scriptedExec struct {
	mu    *sync.Mutex
	cmds  *[]string
	reply func(cmd string) (string, error)
}

func (e scriptedExec) Root(ctx context.Context, cmd string) (string, error) {
	e.mu.Lock()
	*e.cmds = append(*e.cmds, cmd)
	e.mu.Unlock()
	if e.reply != nil {
		return e.reply(cmd)
	}
	return "", nil
}
func (scriptedExec) Close() error { return nil }

type uenv struct {
	*env
	mu     sync.Mutex
	cmds   []string
	ctrs   []map[string]any
	image  map[string]string // labels of the image itself
	dialed []string
	reply  func(cmd string) (string, error)
	tid    int64
	down   int // how many more requests the proxy leaves unanswered
}

func composeCtr(state, status, imageID string) map[string]any {
	return map[string]any{"Id": "0123456789abcdef0123456789abcdef", "Names": []string{"/web"}, "Image": "nginx:1.27", "ImageID": imageID, "State": state, "Status": status,
		"Labels": map[string]string{updater.LabelProject: "stack", updater.LabelService: "web", updater.LabelWorkingDir: "/opt/stack", updater.LabelConfigs: "/opt/stack/compose.yml"}}
}

func usetup(t *testing.T, mode jobs.Trust) *uenv {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, _, _ := secrets.OpenBox(dir)
	u := &uenv{env: &env{st: st, now: time.Date(2026, 12, 20, 3, 0, 5, 0, time.UTC)}}
	u.ctrs = []map[string]any{composeCtr("running", "Up 2 hours", "sha256:"+strings.Repeat("a", 64))}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			w.WriteHeader(403) // the proxy is read-only: Lighthouse must never write to it
			return
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.down > 0 {
			u.down--
			panic(http.ErrAbortHandler)
		}
		if strings.HasPrefix(r.URL.Path, "/images/") {
			json.NewEncoder(w).Encode(map[string]any{"Config": map[string]any{"Labels": u.image}})
			return
		}
		json.NewEncoder(w).Encode(u.ctrs)
	}))
	t.Cleanup(proxy.Close)
	u.s = New(st, box, secrets.NewVault())
	u.s.Now = func() time.Time { return u.now }
	healthPoll = time.Millisecond
	osPoll = time.Millisecond
	cfg := map[string]string{"url": proxy.URL, "patch_addr": "10.0.0.7", "patch_host_key": testHostKey, "mode": string(mode)}
	u.tid, _ = st.CreateTarget("VM", "docker", cfg)
	u.s.Dial = func(ctx context.Context, addr string, hk ssh.PublicKey, c patch.Cred) (patch.Executor, error) {
		u.mu.Lock()
		u.dialed = append(u.dialed, c.User+"@"+addr)
		u.mu.Unlock()
		return scriptedExec{&u.mu, &u.cmds, u.reply}, nil
	}
	return u
}

// containerJob previews a container update like the web layer does and stores it.
func (u *uenv) containerJob(t *testing.T, name string) *jobs.Job {
	tg, _ := u.st.Target(u.tid)
	p, err := u.s.PlanContainer(context.Background(), tg, name)
	if err != nil {
		t.Fatal(err)
	}
	j := &jobs.Job{Name: "Update " + name, Kind: jobs.KindContainer, TargetID: u.tid, Action: "update", Subject: name, Label: "Update " + name, Trust: tg.Mode(),
		State: jobs.Preview, When: jobs.When{Mode: jobs.ModeNow}, Params: p.Params(), Guard: jobs.Guardrails{HealthCheck: true}}
	if err := u.st.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	return j
}

func (u *uenv) login(j *jobs.Job) {
	u.s.Vault.Put(JobKey(j.ID), EncodeCred(patch.Cred{User: "lighthouse", Password: []byte("pw")}), time.Hour)
}

func TestContainerUpdateRunsComposeCommandsOverSSH(t *testing.T) {
	u := usetup(t, jobs.TrustManual)
	j := u.containerJob(t, "web")
	wantCmds := "docker compose -p stack --project-directory /opt/stack -f /opt/stack/compose.yml pull web\ndocker compose -p stack --project-directory /opt/stack -f /opt/stack/compose.yml up -d web"
	if j.P("commands") != wantCmds {
		t.Fatalf("preview commands:\n%s", j.P("commands"))
	}
	u.login(j)
	// after "up -d" the container runs the new image
	u.reply = func(cmd string) (string, error) {
		if strings.Contains(cmd, "'up'") {
			u.ctrs = []map[string]any{composeCtr("running", "Up 3 seconds (healthy)", "sha256:"+strings.Repeat("b", 64))}
		}
		return "pulled\n", nil
	}
	if err := u.s.Engine.Run(context.Background(), j.ID, "faith"); err != nil {
		t.Fatal(err)
	}
	got, _ := u.st.Job(j.ID)
	if got.State != jobs.Done || !got.LastOK {
		t.Fatalf("state %s: %s", got.State, got.LastMsg)
	}
	if len(u.cmds) != 2 || !strings.Contains(u.cmds[0], "'pull' 'web'") || !strings.Contains(u.cmds[1], "'up' '-d' 'web'") {
		t.Fatalf("commands: %v", u.cmds)
	}
	for _, c := range u.cmds {
		if strings.Contains(c, "sh -c") || strings.Contains(c, ";") {
			t.Fatalf("the update must run as plain arguments, not shell text: %s", c)
		}
	}
	if got.P("prev_image") != "sha256:"+strings.Repeat("a", 64) || got.P("new_image") != "sha256:"+strings.Repeat("b", 64) {
		t.Fatalf("the previous image digest must be kept for rollback: %v", got.Params)
	}
	if u.dialed[0] != "lighthouse@10.0.0.7:22" {
		t.Fatalf("dialed %v", u.dialed)
	}
	ls, _ := u.st.JobLog(j.ID, 0)
	var log string
	for _, l := range ls {
		log += l.Line + "\n"
	}
	if !strings.Contains(log, "docker compose") || !strings.Contains(log, "running and healthy") || strings.Contains(log, "pw") {
		t.Fatalf("log:\n%s", log)
	}
}

func TestContainerWithoutComposeLabelsIsUpdateManually(t *testing.T) {
	u := usetup(t, jobs.TrustManual)
	u.ctrs[0]["Labels"] = map[string]string{}
	tg, _ := u.st.Target(u.tid)
	p, err := u.s.PlanContainer(context.Background(), tg, "web")
	if err != nil || p.Manual == "" || len(p.Commands) != 0 || !strings.Contains(p.Manual, "update it manually") {
		t.Fatalf("plan: %+v %v", p, err)
	}
	j := &jobs.Job{Name: "x", Kind: jobs.KindContainer, TargetID: u.tid, Action: "update", Subject: "web", Label: "x", Trust: jobs.TrustManual, State: jobs.Preview,
		When: jobs.When{Mode: jobs.ModeNow}, Params: map[string]string{"commands": "x"}}
	u.st.SaveJob(j)
	u.login(j)
	u.s.Engine.Run(context.Background(), j.ID, "faith")
	got, _ := u.st.Job(j.ID)
	if got.State != jobs.Failed || !strings.Contains(got.LastMsg, "update manually") || len(u.cmds) != 0 || len(u.dialed) != 0 {
		t.Fatalf("%s %q cmds=%v dialed=%v", got.State, got.LastMsg, u.cmds, u.dialed)
	}
}

// Lighthouse updates itself only when a person allowed it. The last step runs as a unit of the machine, because it
// replaces the Lighthouse that started it.
func TestLighthouseUpdatesItselfOnlyWhenAllowed(t *testing.T) {
	old := strings.Repeat("a", 64)
	for _, c := range []struct {
		name, now string // what runs after the restart
		dies, ok  bool
	}{{"replaced", strings.Repeat("b", 64), true, true}, {"restarted on the old image", old, true, false}, {"nothing new", old, false, true}} {
		u := usetup(t, jobs.TrustManual)
		u.ctrs[0]["Names"] = []string{"/lighthouse"}
		tg, _ := u.st.Target(u.tid)
		u.st.UpdateTarget(u.tid, "VM", map[string]string{"url": tg.Config["url"], "patch_addr": "10.0.0.7", "patch_host_key": testHostKey, "mode": "manual", "win_on": "1", "win_all": "1"})
		tg, _ = u.st.Target(u.tid)
		if p, _ := u.s.PlanContainer(context.Background(), tg, "lighthouse"); p.Policy != jobs.PolicyNever {
			t.Fatalf("it must be off until someone allows it, also when every container updates by itself: %s", p.Policy)
		}
		u.st.SetContainerPolicy(u.tid, "lighthouse", jobs.PolicyManual)
		j := u.containerJob(t, "lighthouse")
		cmds := strings.Split(j.P("commands"), "\n")
		if len(cmds) != 2 || !strings.HasSuffix(cmds[0], " pull web") || !strings.HasPrefix(cmds[1], "systemd-run --quiet --wait --collect --unit=lighthouse-self docker compose -p stack ") || !strings.HasSuffix(cmds[1], " up -d web") {
			t.Fatalf("commands %q", cmds)
		}
		u.login(j)
		gone := make(chan struct{})
		u.reply = func(cmd string) (string, error) {
			if strings.Contains(cmd, "'up'") && c.dies { // from here this Lighthouse is no more
				close(gone)
				select {}
			}
			return "", nil
		}
		if !c.dies {
			u.s.Engine.Run(context.Background(), j.ID, "x")
		} else {
			go u.s.Engine.Run(context.Background(), j.ID, "x")
			<-gone
			if g, _ := u.st.Job(j.ID); g.P("handoff") != "1" {
				t.Fatal("not written down before Lighthouse is replaced")
			}
			next := New(u.st, u.s.Box, secrets.NewVault()) // the new Lighthouse
			u.mu.Lock()
			u.ctrs[0]["ImageID"] = "sha256:" + c.now
			u.down = 2 // the proxy is not reachable at once
			u.mu.Unlock()
			next.Engine.Recover()
			u.s = next
		}
		g := u.settled(t, j.ID)
		if (g.State == jobs.Done) != c.ok || g.P("handoff") != "" {
			t.Errorf("%s: %s %q", c.name, g.State, g.LastMsg)
		}
		if err := (container{u.s}).Rollback(context.Background(), g, nil); err == nil {
			t.Error("a rollback would stop half way")
		}
	}
}

// The proxy is replaced by its own update, so Docker does not answer for a moment, and an update that breaks it
// must still be undone: both go over SSH.
func TestProxyUpdateSurvivesLosingTheProxy(t *testing.T) {
	for _, broken := range []bool{false, true} {
		u := usetup(t, jobs.TrustManual)
		old := HealthWait
		HealthWait = 100 * time.Millisecond
		t.Cleanup(func() { HealthWait = old })
		u.ctrs[0]["Names"] = []string{"/docker-proxy"}
		j := u.containerJob(t, "docker-proxy")
		j.Guard.AutoRollback = true
		u.st.SaveJob(j)
		u.login(j)
		u.reply = func(cmd string) (string, error) {
			u.mu.Lock()
			defer u.mu.Unlock()
			switch {
			case strings.Contains(cmd, "'--force-recreate'"):
				u.down = 0
			case strings.Contains(cmd, "'up'"):
				u.down = 3
				if broken {
					u.down = 1 << 30
				}
			}
			return "", nil
		}
		if err := u.s.Engine.Run(context.Background(), j.ID, "faith"); err != nil {
			t.Fatal(err)
		}
		want := jobs.Done
		if broken {
			want = jobs.RolledBack
		}
		got, _ := u.st.Job(j.ID)
		if got.State != want || broken && !strings.Contains(got.LastMsg, "Docker did not answer") {
			t.Errorf("broken=%v: %s %q %v", broken, got.State, got.LastMsg, u.cmds)
		}
	}
}

// "Every container here" was ticked when the proxy could not be updated, so it needs its own yes.
func TestEveryContainerLeavesTheProxyOut(t *testing.T) {
	u := usetup(t, jobs.TrustScheduled)
	tg, _ := u.st.Target(u.tid)
	tg.Config["win_on"], tg.Config["win_all"] = "1", "1"
	if err := u.st.UpdateTarget(tg.ID, tg.Name, tg.Config); err != nil {
		t.Fatal(err)
	}
	if p := u.st.ContainerPolicy(u.tid, "web", "nginx:1.27"); p != jobs.PolicyAuto {
		t.Errorf("web: %s", p)
	}
	if p := u.st.ContainerPolicy(u.tid, "docker-proxy", "x"); p != jobs.PolicyManual {
		t.Errorf("proxy: %s", p)
	}
	u.st.SetContainerPolicy(u.tid, "docker-proxy", jobs.PolicyAuto)
	if p := u.st.ContainerPolicy(u.tid, "docker-proxy", "x"); p != jobs.PolicyAuto {
		t.Errorf("proxy, allowed by itself: %s", p)
	}
}

func TestContainerPolicyBlocksUpdates(t *testing.T) {
	u := usetup(t, jobs.TrustScheduled)
	u.st.SetContainerPolicy(u.tid, "web", jobs.PolicyNever)
	j := u.containerJob(t, "web")
	u.login(j)
	u.s.Engine.Run(context.Background(), j.ID, "faith")
	if got, _ := u.st.Job(j.ID); got.State != jobs.Failed || !strings.Contains(got.LastMsg, "switched off") || len(u.cmds) != 0 {
		t.Fatalf("policy never: %s %q %v", got.State, got.LastMsg, u.cmds)
	}
	// a window only touches Auto containers
	u.st.SetContainerPolicy(u.tid, "web", jobs.PolicyManual)
	j2 := u.containerJob(t, "web")
	j2.When = jobs.When{Mode: jobs.ModeWindow, Days: 127, Start: "03:00"}
	j2.Trust, j2.State, j2.Next = jobs.TrustScheduled, jobs.Armed, u.now.Add(-time.Second)
	u.st.SaveJob(j2)
	u.login(j2)
	u.s.Tick(context.Background())
	if got, _ := u.st.Job(j2.ID); got.LastOK || !strings.Contains(got.LastMsg, "by itself") || len(u.cmds) != 0 {
		t.Fatalf("manual policy in a window: %+v %v", got.LastMsg, u.cmds)
	}
}

func TestUpdateRefusedWhenCommandsChangedSincePreview(t *testing.T) {
	u := usetup(t, jobs.TrustManual)
	j := u.containerJob(t, "web")
	u.login(j)
	u.ctrs[0]["Labels"].(map[string]string)[updater.LabelWorkingDir] = "/somewhere/else" // moved after the preview
	u.s.Engine.Run(context.Background(), j.ID, "faith")
	if got, _ := u.st.Job(j.ID); got.State != jobs.Failed || !strings.Contains(got.LastMsg, "Preview it again") || len(u.cmds) != 0 {
		t.Fatalf("%s %q %v", got.State, got.LastMsg, u.cmds)
	}
}

func TestNotifyOnlyRefusesAndNoLoginRefuses(t *testing.T) {
	u := usetup(t, jobs.TrustNotify)
	j := u.containerJob(t, "web")
	u.login(j)
	u.s.Engine.Run(context.Background(), j.ID, "faith")
	if got, _ := u.st.Job(j.ID); got.State != jobs.Failed || !strings.Contains(got.LastMsg, "Notify only") || len(u.dialed) != 0 {
		t.Fatalf("notify only: %s %q", got.State, got.LastMsg)
	}
	m := usetup(t, jobs.TrustManual)
	j2 := m.containerJob(t, "web") // no login typed for it
	m.s.Engine.Run(context.Background(), j2.ID, "faith")
	if got, _ := m.st.Job(j2.ID); got.State != jobs.Failed || !strings.Contains(got.LastMsg, "SSH login") || len(m.dialed) != 0 {
		t.Fatalf("no login: %s %q", got.State, got.LastMsg)
	}
}

func TestHealthCheckFailsAndRollbackRestoresPreviousImage(t *testing.T) {
	u := usetup(t, jobs.TrustManual)
	HealthWait = 40 * time.Millisecond
	t.Cleanup(func() { HealthWait = 90 * time.Second })
	j := u.containerJob(t, "web")
	u.login(j)
	u.reply = func(cmd string) (string, error) {
		if strings.Contains(cmd, "'up'") && !strings.Contains(cmd, "force-recreate") {
			u.ctrs = []map[string]any{composeCtr("running", "Up 3 seconds (unhealthy)", "sha256:"+strings.Repeat("b", 64))}
		}
		if strings.Contains(cmd, "force-recreate") {
			u.ctrs = []map[string]any{composeCtr("running", "Up 2 seconds (healthy)", "sha256:"+strings.Repeat("a", 64))}
		}
		return "", nil
	}
	u.s.Engine.Run(context.Background(), j.ID, "faith")
	got, _ := u.st.Job(j.ID)
	if got.State != jobs.Failed || !strings.Contains(got.LastMsg, "not running and healthy") {
		t.Fatalf("an unhealthy container must fail the job: %s %q", got.State, got.LastMsg)
	}
	u.cmds = nil
	if err := u.s.Engine.Rollback(context.Background(), j.ID, "faith"); err != nil {
		t.Fatal(err)
	}
	got, _ = u.st.Job(j.ID)
	if got.State != jobs.RolledBack {
		t.Fatalf("state %s", got.State)
	}
	if len(u.cmds) != 2 || !strings.Contains(u.cmds[0], "'docker' 'tag' 'sha256:"+strings.Repeat("a", 64)+"' 'nginx:1.27'") || !strings.Contains(u.cmds[1], "'--force-recreate' 'web'") {
		t.Fatalf("rollback commands: %v", u.cmds)
	}
}

func TestAutomaticRollbackWhenGuardrailSet(t *testing.T) {
	u := usetup(t, jobs.TrustManual)
	HealthWait = 40 * time.Millisecond
	t.Cleanup(func() { HealthWait = 90 * time.Second })
	j := u.containerJob(t, "web")
	j.Guard.AutoRollback = true
	u.st.SaveJob(j)
	u.login(j)
	u.reply = func(cmd string) (string, error) {
		if strings.Contains(cmd, "force-recreate") {
			u.ctrs = []map[string]any{composeCtr("running", "Up 2 seconds (healthy)", "sha256:"+strings.Repeat("a", 64))}
		} else if strings.Contains(cmd, "'up'") {
			u.ctrs = []map[string]any{composeCtr("exited", "Exited (1) 2 seconds ago", "sha256:"+strings.Repeat("b", 64))}
		}
		return "", nil
	}
	u.s.Engine.Run(context.Background(), j.ID, "faith")
	if got, _ := u.st.Job(j.ID); got.State != jobs.RolledBack {
		t.Fatalf("auto rollback: %s %q", got.State, got.LastMsg)
	}
}

func TestDiskCheckStopsBeforeAnythingChanges(t *testing.T) {
	u := usetup(t, jobs.TrustManual)
	j := u.containerJob(t, "web")
	j.Guard.DiskCheck = true
	u.st.SaveJob(j)
	u.login(j)
	u.reply = func(cmd string) (string, error) {
		if strings.Contains(cmd, "'df'") {
			return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 10000000 9500000 100000 99% /\n", nil
		}
		return "", nil
	}
	u.s.Engine.Run(context.Background(), j.ID, "faith")
	got, _ := u.st.Job(j.ID)
	if got.State != jobs.Failed || !strings.Contains(got.LastMsg, "not enough disk space") {
		t.Fatalf("%s %q", got.State, got.LastMsg)
	}
	for _, c := range u.cmds {
		if strings.Contains(c, "compose") {
			t.Fatalf("an update ran on a full disk: %v", u.cmds)
		}
	}
}

func TestArmedModeUsesTheStoredEncryptedLogin(t *testing.T) {
	u := usetup(t, jobs.TrustArmed)
	box, _, _ := secrets.OpenBox(t.TempDir())
	u.s.Box = box
	u.st.SetCred(SSHCredKey(u.tid), box.Seal(EncodeCred(patch.Cred{User: "lh-update", Key: []byte("KEY")}), store.CredAAD(SSHCredKey(u.tid))))
	j := u.containerJob(t, "web")
	u.reply = func(cmd string) (string, error) {
		if strings.Contains(cmd, "'up'") {
			u.ctrs = []map[string]any{composeCtr("running", "Up 3 seconds", "sha256:"+strings.Repeat("b", 64))}
		}
		return "", nil
	}
	if err := u.s.Engine.Run(context.Background(), j.ID, "faith"); err != nil {
		t.Fatal(err)
	}
	if got, _ := u.st.Job(j.ID); got.State != jobs.Done || u.dialed[0] != "lh-update@10.0.0.7:22" {
		t.Fatalf("%s %q %v", got.State, got.LastMsg, u.dialed)
	}
}

func TestOSUpdateArmsTimerAndFollowsTheMachineLog(t *testing.T) {
	u := usetup(t, jobs.TrustManual)
	tg, _ := u.st.Target(u.tid)
	p, err := PlanOS(tg, patch.RebootNever, "0123abcd")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Commands, "apt-get -y -o Dpkg::Options::=--force-confold upgrade") || !strings.Contains(p.Commands, "5 seconds") {
		t.Fatalf("commands:\n%s", p.Commands)
	}
	j := &jobs.Job{Name: "OS update", Kind: jobs.KindOS, TargetID: u.tid, Action: "update", Subject: "VM", Label: "Update VM", Trust: jobs.TrustManual, State: jobs.Preview,
		When: jobs.When{Mode: jobs.ModeNow}, Params: map[string]string{"job_id": "0123abcd", "reboot": "never", "commands": p.Commands}}
	u.st.SaveJob(j)
	u.login(j)
	polls := 0
	u.reply = func(cmd string) (string, error) {
		switch {
		case strings.Contains(cmd, "command -v systemd-run"):
			return "ok", nil
		case strings.Contains(cmd, "list-timers"):
			return "x updmon-0123abcd.timer", nil
		case strings.Contains(cmd, "tail -n +"):
			polls++
			switch polls {
			case 1:
				return "== start now\nGet:1 http://deb.debian.org stable InRelease\n", nil
			case 2:
				return "Unpacking libfoo\n== done now\n", nil
			}
		case strings.Contains(cmd, "is-active"):
			return "active\n", nil
		}
		return "", nil
	}
	if err := u.s.Engine.Run(context.Background(), j.ID, "faith"); err != nil {
		t.Fatal(err)
	}
	got, _ := u.st.Job(j.ID)
	if got.State != jobs.Done {
		t.Fatalf("%s %q", got.State, got.LastMsg)
	}
	armed := false
	for _, c := range u.cmds {
		if strings.Contains(c, "systemd-run --quiet --unit=updmon-0123abcd --on-active=5s") {
			armed = true
		}
	}
	if !armed {
		t.Fatalf("the timer was not armed with a near-zero delay: %v", u.cmds)
	}
	ls, _ := u.st.JobLog(j.ID, 0)
	var log string
	for _, l := range ls {
		log += l.Line + "\n"
	}
	if !strings.Contains(log, "Unpacking libfoo") || got.P("handoff") != "" {
		t.Fatalf("the machine's own log must be shown, and the hand-off flag cleared at the end:\n%s", log)
	}
}

func TestOSUpdateFailsWhenScriptStopsEarly(t *testing.T) {
	u := usetup(t, jobs.TrustManual)
	tg, _ := u.st.Target(u.tid)
	p, _ := PlanOS(tg, patch.RebootNever, "0123abcd")
	j := &jobs.Job{Name: "OS update", Kind: jobs.KindOS, TargetID: u.tid, Action: "update", Subject: "VM", Label: "Update VM", Trust: jobs.TrustManual, State: jobs.Preview,
		When: jobs.When{Mode: jobs.ModeNow}, Params: map[string]string{"job_id": "0123abcd", "reboot": "never", "commands": p.Commands}}
	u.st.SaveJob(j)
	u.login(j)
	u.reply = func(cmd string) (string, error) {
		switch {
		case strings.Contains(cmd, "command -v systemd-run"):
			return "ok", nil
		case strings.Contains(cmd, "list-timers"):
			return "updmon-0123abcd.timer", nil
		case strings.Contains(cmd, "tail -n +"):
			return "== start now\nE: Could not get lock\n", nil
		case strings.Contains(cmd, "is-active"):
			return "failed\n", nil
		}
		return "", nil
	}
	u.s.Engine.Run(context.Background(), j.ID, "faith")
	if got, _ := u.st.Job(j.ID); got.State != jobs.Failed || !strings.Contains(got.LastMsg, "stopped before it finished") {
		t.Fatalf("%s %q", got.State, got.LastMsg)
	}
}
