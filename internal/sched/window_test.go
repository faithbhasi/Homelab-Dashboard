package sched

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

func scheduledEnv(t *testing.T) *uenv {
	u := usetup(t, jobs.TrustScheduled)
	box, _, _ := secrets.OpenBox(t.TempDir())
	u.s.Box = box
	u.st.SetCred(SSHCredKey(u.tid), box.Seal(EncodeCred(patch.Cred{User: "lh-update", Key: []byte("KEY")}), store.CredAAD(SSHCredKey(u.tid))))
	return u
}

func (u *uenv) setWindow(t *testing.T, w Window) *store.Target {
	tg, _ := u.st.Target(u.tid)
	w.Config(tg.Config)
	if err := u.st.UpdateTarget(u.tid, tg.Name, tg.Config); err != nil {
		t.Fatal(err)
	}
	tg, _ = u.st.Target(u.tid)
	return tg
}

func TestWindowArmsOnlyAutoContainersAndNothingInOtherModes(t *testing.T) {
	u := scheduledEnv(t)
	w := Window{On: true, Days: 0x7f, Start: "03:00", Late: 10, Containers: true}
	tg := u.setWindow(t, w)
	// default policy for an app is Manual: nothing is armed
	if err := u.s.SyncWindow(context.Background(), tg, "faith"); err != nil {
		t.Fatal(err)
	}
	if js, _ := u.st.ActiveJobs(); len(js) != 0 {
		t.Fatalf("a Manual container must not be scheduled: %d", len(js))
	}
	u.st.SetContainerPolicy(u.tid, "web", jobs.PolicyAuto)
	u.s.SyncWindow(context.Background(), tg, "faith")
	js, _ := u.st.ActiveJobs()
	if len(js) != 1 || js[0].State != jobs.Armed || js[0].Subject != "web" || js[0].Trust != jobs.TrustScheduled || !js[0].When.Recurring() || js[0].Next.IsZero() {
		t.Fatalf("jobs: %+v", js)
	}
	// syncing again changes nothing
	u.s.SyncWindow(context.Background(), tg, "faith")
	if js2, _ := u.st.ActiveJobs(); len(js2) != 1 || js2[0].ID != js[0].ID {
		t.Fatal("sync must be idempotent")
	}
	// policy goes back to Never: the job goes away
	u.st.SetContainerPolicy(u.tid, "web", jobs.PolicyNever)
	u.s.SyncWindow(context.Background(), tg, "faith")
	if js3, _ := u.st.ActiveJobs(); len(js3) != 0 {
		t.Fatal("a Never container must not stay scheduled")
	}
	// leaving Scheduled removes them too
	u.st.SetContainerPolicy(u.tid, "web", jobs.PolicyAuto)
	u.s.SyncWindow(context.Background(), tg, "faith")
	u.st.SetMode(u.tid, jobs.TrustManual)
	tg, _ = u.st.Target(u.tid)
	u.s.SyncWindow(context.Background(), tg, "faith")
	if js4, _ := u.st.ActiveJobs(); len(js4) != 0 {
		t.Fatal("only Scheduled systems have window jobs")
	}
}

func TestWindowRunsUpdateAtItsTimeAndSkipsWhenTooLate(t *testing.T) {
	u := scheduledEnv(t)
	u.st.SetContainerPolicy(u.tid, "web", jobs.PolicyAuto)
	tg := u.setWindow(t, Window{On: true, Days: 0x7f, Start: "03:00", Late: 10, Containers: true})
	u.s.SyncWindow(context.Background(), tg, "faith")
	js, _ := u.st.ActiveJobs()
	j := js[0]
	u.reply = func(cmd string) (string, error) {
		if strings.Contains(cmd, "'df'") {
			return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 100000000 5000000 95000000 5% /\n", nil
		}
		if strings.Contains(cmd, "'up'") {
			u.ctrs = []map[string]any{composeCtr("running", "Up 3 seconds (healthy)", "sha256:"+strings.Repeat("b", 64))}
		}
		return "", nil
	}
	// 8 minutes late: still inside the window
	u.now = j.Next.Add(8 * time.Minute)
	u.s.Tick(context.Background())
	got, _ := u.st.Job(j.ID)
	if got.LastRun.IsZero() || !got.LastOK || got.State != jobs.Armed || !got.Next.After(u.now) {
		t.Fatalf("ran=%v ok=%v state=%s next=%v msg=%q", got.LastRun, got.LastOK, got.State, got.Next, got.LastMsg)
	}
	if len(u.cmds) < 2 {
		t.Fatalf("commands: %v", u.cmds)
	}
	// the next run, 11 minutes late: skipped, nothing runs
	u.cmds = nil
	u.now = got.Next.Add(11 * time.Minute)
	u.s.Tick(context.Background())
	got, _ = u.st.Job(j.ID)
	if got.LastOK || !strings.Contains(got.LastMsg, "skipped") || len(u.cmds) != 0 {
		t.Fatalf("a run more than 10 minutes late must be skipped: %q %v", got.LastMsg, u.cmds)
	}
}

func TestOneOffWindowRunsOnceAndIsNotRearmedWhenPast(t *testing.T) {
	u := scheduledEnv(t)
	at := u.now.Add(2 * time.Hour).Truncate(time.Minute)
	tg := u.setWindow(t, Window{On: true, Once: true, At: at, Late: 10, OS: true})
	if err := u.s.SyncWindow(context.Background(), tg, "faith"); err != nil {
		t.Fatal(err)
	}
	js, _ := u.st.ActiveJobs()
	if len(js) != 1 || js[0].Kind != jobs.KindOS || js[0].When.Mode != jobs.ModeAt || !js[0].When.At.Equal(at) {
		t.Fatalf("%+v", js)
	}
	// a one-off in the past is not armed
	u.now = at.Add(time.Hour)
	for _, j := range js {
		u.s.Engine.Cancel(j, "x", "")
	}
	tg, _ = u.st.Target(u.tid)
	u.s.SyncWindow(context.Background(), tg, "faith")
	if js, _ := u.st.ActiveJobs(); len(js) != 0 {
		t.Fatalf("a one-off whose time has passed must not be armed again: %+v", js[0])
	}
}

func TestWindowValidation(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	for name, w := range map[string]Window{
		"nothing to update": {On: true, Days: 1, Start: "03:00", Late: 10},
		"no days":           {On: true, Start: "03:00", Late: 10, OS: true},
		"bad time":          {On: true, Days: 1, Start: "3am", Late: 10, OS: true},
		"past one-off":      {On: true, Once: true, At: now.Add(-time.Hour), Late: 10, OS: true},
		"too late":          {On: true, Days: 1, Start: "03:00", Late: 500, OS: true},
	} {
		if w.Validate(now) == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if err := (Window{On: true, Days: 0x41, Start: "03:30", Late: 10, OS: true, Containers: true}).Validate(now); err != nil {
		t.Fatal(err)
	}
}

// ---- guardrails: backup check and snapshot through a fake Proxmox

func pveEnv(t *testing.T, backupAt time.Time) (*uenv, *store.Target, *[]string) {
	u := usetup(t, jobs.TrustManual)
	var posts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && strings.Contains(r.URL.Path, "/tasks"):
			if backupAt.IsZero() {
				w.Write([]byte(`{"data":[]}`))
				return
			}
			w.Write([]byte(`{"data":[{"type":"vzdump","status":"OK","endtime":` + strconv.FormatInt(backupAt.Unix(), 10) + `}]}`))
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/snapshot"):
			posts = append(posts, r.URL.Path+" "+r.Header.Get("Authorization"))
			w.Write([]byte(`{"data":"UPID"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	box, _, _ := secrets.OpenBox(t.TempDir())
	u.s.Box = box
	pid, _ := u.st.CreateTarget("pve", "proxmox", map[string]string{"url": srv.URL, "token_id": "ro@pve!t"})
	px, _ := u.st.Target(pid)
	u.st.SetTargetSecret(pid, box.Seal([]byte("readsecret"), px.AAD()))
	tg, _ := u.st.Target(u.tid)
	tg.Config["pve_guest"] = strconv.FormatInt(pid, 10) + ":node1:qemu:100"
	u.st.UpdateTarget(u.tid, tg.Name, tg.Config)
	tg, _ = u.st.Target(u.tid)
	return u, tg, &posts
}

func TestBackupGuardBlocksAnOldOrMissingBackup(t *testing.T) {
	for name, at := range map[string]time.Time{"missing": {}, "old": time.Now().Add(-72 * time.Hour)} {
		u, _, _ := pveEnv(t, at)
		u.now = time.Now()
		j := u.containerJob(t, "web")
		j.Guard.BackupHours = 24
		u.st.SaveJob(j)
		u.login(j)
		u.s.Engine.Run(context.Background(), j.ID, "faith")
		got, _ := u.st.Job(j.ID)
		if got.State != jobs.Failed || !strings.Contains(got.LastMsg, "backup") {
			t.Fatalf("%s: %s %q", name, got.State, got.LastMsg)
		}
		for _, c := range u.cmds {
			if strings.Contains(c, "'pull'") {
				t.Fatalf("%s: an update ran without a recent backup", name)
			}
		}
	}
}

func TestBackupGuardPassesAndSnapshotIsTakenFirst(t *testing.T) {
	u, tg, posts := pveEnv(t, time.Now().Add(-2*time.Hour))
	u.now = time.Now()
	px := u.s.GuestOf(tg).Proxmox
	u.st.SetCred(SnapshotCredKey(px.ID), u.s.Box.Seal([]byte("snap@pve!s\x00snapsecret"), store.CredAAD(SnapshotCredKey(px.ID))))
	j := u.containerJob(t, "web")
	j.Guard.BackupHours, j.Guard.Snapshot = 24, true
	u.st.SaveJob(j)
	u.login(j)
	u.reply = func(cmd string) (string, error) {
		if strings.Contains(cmd, "'up'") {
			u.ctrs = []map[string]any{composeCtr("running", "Up 3 seconds (healthy)", "sha256:"+strings.Repeat("b", 64))}
		}
		return "", nil
	}
	u.s.Engine.Run(context.Background(), j.ID, "faith")
	got, _ := u.st.Job(j.ID)
	if got.State != jobs.Done {
		t.Fatalf("%s %q", got.State, got.LastMsg)
	}
	if len(*posts) != 1 || !strings.Contains((*posts)[0], "/nodes/node1/qemu/100/snapshot") || !strings.Contains((*posts)[0], "PVEAPIToken=snap@pve!s=snapsecret") {
		t.Fatalf("snapshot: %v", *posts)
	}
	if got.P("snapshot") == "" {
		t.Error("the snapshot name must be kept on the job")
	}
}

func TestSnapshotWithoutATokenStopsTheUpdate(t *testing.T) {
	u, _, _ := pveEnv(t, time.Now())
	u.now = time.Now()
	j := u.containerJob(t, "web")
	j.Guard.Snapshot = true
	u.st.SaveJob(j)
	u.login(j)
	u.s.Engine.Run(context.Background(), j.ID, "faith")
	got, _ := u.st.Job(j.ID)
	if got.State != jobs.Failed || !strings.Contains(got.LastMsg, "snapshot token") {
		t.Fatalf("%s %q", got.State, got.LastMsg)
	}
}
