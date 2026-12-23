package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"net/url"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
)

type fakeExec struct {
	cmds *[]string
	out  string
}

func (f fakeExec) Root(ctx context.Context, cmd string) (string, error) {
	*f.cmds = append(*f.cmds, cmd)
	return f.out, nil
}
func (fakeExec) Close() error { return nil }

func TestScriptsRunAndSchedule(t *testing.T) {
	h := newHarness(t)
	sec, _ := h.setupAdmin()
	h.askAll()
	tok := h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.signIn(sec, 30)
	u, _ := h.st.UserByName("admin")

	var cmds []string
	var dialUser string
	h.srv.Sched.Dial = func(ctx context.Context, addr string, hk ssh.PublicKey, c patch.Cred) (patch.Executor, error) {
		dialUser = c.User + "@" + addr + ":" + string(c.Password)
		return fakeExec{&cmds, "hello from the host\n"}, nil
	}
	const hostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dkTrHzmpK"
	id, _ := h.st.CreateTarget("Docker VM", "linux", map[string]string{"addr": "10.0.0.9", "patch_addr": "10.0.0.9", "patch_host_key": hostKey})
	tok = h.csrf("/automation")
	send := func(path string, extra url.Values) int {
		v := url.Values{"csrf": {tok}, "password": {goodPW}, "code": {auth.TOTP(sec, time.Now().Unix(), 6)}}
		for k, x := range extra {
			v[k] = x
		}
		h.st.SetUserTOTPStep(u.ID, 0)
		c, _, _ := h.post(path, v)
		return c
	}
	// a system without patching switched on is not offered
	if _, body, _ := h.get("/automation/new?what=script"); !strings.Contains(body, "No system can run scripts yet") {
		t.Fatal("a system that is not set up for patching must not be offered")
	}
	h.st.SetPatchEnabled(id, true)

	if c := send("/scripts", url.Values{"name": {"Clean logs"}, "body": {"journalctl --vacuum-time=14d"}, "password": {"wrong password wrong password"}}); c != 401 {
		t.Fatalf("save with a wrong password: %d", c)
	}
	if scs, _ := h.st.Scripts(); len(scs) != 0 {
		t.Fatal("saved without confirmation")
	}
	if c := send("/scripts", url.Values{"name": {"Clean logs"}, "body": {"journalctl --vacuum-time=14d"}}); c != 303 {
		t.Fatalf("save: %d", c)
	}
	scs, _ := h.st.Scripts()
	if len(scs) != 1 {
		t.Fatal("not saved")
	}
	sp := "/scripts/" + itoa(scs[0].ID)
	run := url.Values{"script": {itoa(scs[0].ID)}, "repeat": {"now"}, "system": {itoa(id)}, "ssh_user": {"root"}, "ssh_password": {"a long ssh password for root!"}}
	if c, _, _ := h.post("/schedules", url.Values{"script": {itoa(scs[0].ID)}, "repeat": {"now"}, "system": {itoa(id)}, "ssh_user": {"root"}, "ssh_password": {"x"}}); c != 403 {
		t.Fatalf("run without the CSRF token: %d", c)
	}
	if c := send("/schedules", url.Values{"script": {itoa(scs[0].ID)}, "repeat": {"now"}, "system": {itoa(id)}, "ssh_user": {"root; rm"}, "ssh_password": {"x"}}); c != 400 {
		t.Fatalf("bad user: %d", c)
	}
	if c := send("/schedules", run); c != 303 {
		t.Fatalf("run: %d", c)
	}
	var runs int
	for i := 0; i < 50; i++ {
		rs, _ := h.st.ScriptRuns(scs[0].ID, 5)
		if len(rs) == 1 && rs[0].State == "ok" {
			runs = 1
			if !strings.Contains(rs[0].Output, "hello from the host") {
				t.Fatalf("output: %q", rs[0].Output)
			}
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if runs != 1 || len(cmds) != 1 || cmds[0] != "journalctl --vacuum-time=14d" || dialUser != "root@10.0.0.9:22:a long ssh password for root!" {
		t.Fatalf("run did not happen: runs=%d cmds=%v dial=%q", runs, cmds, dialUser)
	}
	_, body, _ := h.get("/settings/audit")
	if !strings.Contains(body, "Run Clean logs on") || strings.Contains(body, "a long ssh password") {
		t.Error("audit missing, or leaks the password")
	}

	// scheduling: the SSH login is held in memory for the task and the script runs from the scheduler
	sched1 := url.Values{"name": {"Nightly clean"}, "subject": {"s|" + itoa(scs[0].ID) + "|" + itoa(id)}, "action": {"run"}, "repeat": {"weekly"}, "day": {"0", "1"}, "time": {"03:00"}}
	if c := send("/schedules", sched1); c != 400 {
		t.Fatalf("scheduling without a login: %d", c)
	}
	sched1.Set("ssh_user", "root")
	sched1.Set("ssh_password", "scheduled ssh password value")
	if c := send("/schedules", sched1); c != 303 {
		t.Fatalf("schedule: %d", c)
	}
	ts, _ := h.st.Tasks()
	if len(ts) != 1 || ts[0].Kind != "script" || !h.srv.Vault.Has(sched.VaultKey(ts[0].ID)) {
		t.Fatalf("task: %+v", ts)
	}
	if h.st.TaskCred(ts[0].ID) != "" {
		t.Fatal("login stored although storage is off")
	}
	cmds = nil
	h.st.SetTaskEnabled(ts[0].ID, true, time.Now().Add(-time.Second))
	h.srv.Sched.Tick(context.Background())
	rs, _ := h.st.ScriptRuns(scs[0].ID, 5)
	if len(cmds) != 1 || len(rs) != 2 || !strings.HasPrefix(rs[0].Actor, "schedule:") {
		t.Fatalf("scheduled run: cmds=%v runs=%d", cmds, len(rs))
	}
	// removing the script removes its task and wipes the login
	if c := send(sp+"/delete", nil); c != 303 {
		t.Fatalf("delete: %d", c)
	}
	if ts, _ := h.st.Tasks(); len(ts) != 0 {
		t.Fatal("the task of a removed script survived")
	}
}
