package store

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

func openTmp(t *testing.T) (*Store, string) {
	p := filepath.Join(t.TempDir(), "j.db")
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, p
}

func TestJobRoundTripAndLog(t *testing.T) {
	st, _ := openTmp(t)
	tid, _ := st.CreateTarget("host", "docker", map[string]string{"url": "http://x"})
	j := &jobs.Job{Name: "web", Kind: jobs.KindContainer, TargetID: tid, Action: "update", Subject: "web", Label: "Update web", Trust: jobs.TrustManual,
		State: jobs.Preview, When: jobs.When{Mode: jobs.ModeWindow, Days: 5, Start: "03:30", Length: time.Hour}, Params: map[string]string{"service": "web"},
		Guard: jobs.Guardrails{DiskCheck: true, HealthCheck: true}}
	if err := st.SaveJob(j); err != nil || j.ID == 0 {
		t.Fatal(err)
	}
	got, err := st.Job(j.ID)
	if err != nil || got.Params["service"] != "web" || got.When.Length != time.Hour || got.When.Days != 5 || !got.Guard.DiskCheck || got.State != jobs.Preview {
		t.Fatalf("%+v %v", got, err)
	}
	if list, _ := st.Jobs(10); len(list) != 0 {
		t.Fatal("previews are not listed: nobody confirmed them")
	}
	got.State = jobs.Armed
	st.SaveJob(got)
	if list, _ := st.Jobs(10); len(list) != 1 {
		t.Fatal("armed job must be listed")
	}
	for i := 0; i < MaxJobLog+50; i++ {
		st.AddLog(j.ID, "info", "line")
	}
	st.AddLog(j.ID, "error", "last")
	ls, _ := st.JobLog(j.ID, 0)
	if len(ls) > MaxJobLog+1 || ls[len(ls)-1].Line != "last" || ls[len(ls)-1].Level != "error" {
		t.Fatalf("log cap: %d", len(ls))
	}
	after, _ := st.JobLog(j.ID, ls[len(ls)-2].ID)
	if len(after) != 1 {
		t.Fatal("log after id")
	}
	st.DeleteTasksFor(tid)
	if _, err := st.Job(j.ID); err == nil {
		t.Fatal("deleting a system must delete its jobs")
	}
	if ls, _ := st.JobLog(j.ID, 0); len(ls) != 0 {
		t.Fatal("and their logs")
	}
}

func TestCredsStoreAndClear(t *testing.T) {
	st, _ := openTmp(t)
	st.SetCred("ssh:1", "sealed-a")
	st.SetCred("registry:ghcr.io", "sealed-b")
	if st.Cred("ssh:1") != "sealed-a" || st.Cred("none") != "" {
		t.Fatal("cred get")
	}
	st.SetCred("ssh:1", "sealed-c")
	if st.Cred("ssh:1") != "sealed-c" || len(st.CredKeys("ssh:")) != 1 {
		t.Fatal("replace")
	}
	st.ClearCreds("ssh:")
	if st.Cred("ssh:1") != "" || st.Cred("registry:ghcr.io") == "" {
		t.Fatal("clear by prefix")
	}
	st.SetCred("registry:ghcr.io", "")
	if st.Cred("registry:ghcr.io") != "" {
		t.Fatal("empty removes")
	}
}

// An old database has tasks and runs but no jobs. Opening it must carry both across, keep task ids
// (a stored credential is sealed to its id), and not do it twice.
func TestMigrateLegacyTasksAndRuns(t *testing.T) {
	st, path := openTmp(t)
	tid, _ := st.CreateTarget("pve", "proxmox", map[string]string{"url": "https://pve:8006"})
	next := time.Date(2026, 12, 27, 3, 0, 0, 0, time.UTC).Unix()
	if _, err := st.db.Exec(`INSERT INTO tasks(id,name,kind,target_id,node,ctype,subject,label,action,days,at,enabled,next_run,last_run,last_ok,last_msg,created,cred_sealed)
VALUES(41,'Nightly reboot','guest',?,'pve1','qemu','100','pve/vm reboot','reboot',65,'03:00',1,?,0,1,'ok',?,'SEALED')`, tid, next, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	st.db.Exec(`INSERT INTO tasks(id,name,kind,target_id,subject,label,action,days,at,enabled,created) VALUES(42,'Paused','docker',?,'web','x','restart',1,'01:00',0,?)`, tid, time.Now().Unix())
	plan := `{"target":"pve","target_id":` + itoa(tid) + `,"addr":"10.0.0.5","job_id":"0123abcd","mode":"proxmox","starts":"2020-01-01T00:00:00Z","ends":"2020-01-01T01:00:00Z","reboot":"never","armed_by":"faith"}`
	st.db.Exec(`INSERT INTO runs(kind,state,plan,log,started) VALUES('manual','done',?,'["12:00:00 Armed on 10.0.0.5"]',?)`, plan, time.Now().Unix())
	st.db.Exec(`INSERT INTO runs(kind,state,plan,log,started) VALUES('manual','aborted',?,'[]',?)`, plan, time.Now().Unix())
	st.db.Exec(`DELETE FROM jobs`)
	st.db.Exec(`DELETE FROM settings WHERE k=?`, settingJobsMigrated)
	st.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tk, err := st.Task(41)
	if err != nil || tk.Name != "Nightly reboot" || tk.When.Days != 65 || tk.When.Start != "03:00" || tk.When.Mode != jobs.ModeWindow || !tk.Enabled || !tk.LastOK || tk.Node != "pve1" || tk.Next.Unix() != next {
		t.Fatalf("task: %+v %v", tk, err)
	}
	if st.TaskCred(41) != "SEALED" {
		t.Fatal("a stored task credential must survive the migration under the same id")
	}
	if p, _ := st.Task(42); p == nil || p.Enabled {
		t.Fatal("a paused task stays paused")
	}
	os, _ := st.JobsByKind(jobs.KindOS)
	if len(os) != 2 {
		t.Fatalf("runs became %d OS jobs", len(os))
	}
	states := os[0].State.Terminal() && os[1].State.Terminal()
	if !states || os[0].P("job_id") != "0123abcd" || os[0].Actor != "faith" {
		t.Fatalf("%+v", os[0])
	}
	if ls, _ := st.JobLog(os[0].ID, 0); len(ls) != 1 || !strings.Contains(ls[0].Line, "Armed on") {
		t.Fatalf("log: %+v", ls)
	}
	// opening again must not copy twice
	st.Close()
	st2, _ := Open(path)
	defer st2.Close()
	if all, _ := st2.Jobs(100); len(all) != 4 {
		t.Fatalf("second open duplicated jobs: %d", len(all))
	}
}

func TestLastUpdatesNamesTheNewestSuccess(t *testing.T) {
	st, _ := openTmp(t)
	tid, _ := st.CreateTarget("host", "docker", map[string]string{"url": "http://x"})
	now := time.Now().Truncate(time.Second)
	mk := func(subject string, ok bool, ago time.Duration) {
		j := &jobs.Job{Name: subject, Kind: jobs.KindContainer, TargetID: tid, Action: "update", Subject: subject, Trust: jobs.TrustManual, State: jobs.Preview,
			LastRun: now.Add(-ago), LastOK: ok, Finished: now.Add(-ago)}
		if err := st.SaveJob(j); err != nil {
			t.Fatal(err)
		}
	}
	mk("web", true, 5*time.Hour)
	mk("web", true, 2*time.Hour)
	mk("db", false, time.Hour) // a failed run is not an installed update
	got := st.LastUpdates()
	if d := now.Sub(got[itoa(tid)+"/web"]); d < 119*time.Minute || d > 121*time.Minute {
		t.Fatalf("web: %v", got)
	}
	if _, ok := got[itoa(tid)+"/db"]; ok {
		t.Fatalf("a failed update must not count: %v", got)
	}
	if _, ok := got[itoa(tid)]; ok {
		t.Fatal("updating a container does not patch its host")
	}
	// the job of a machine carries the machine's name, which can change later
	if err := st.SaveJob(&jobs.Job{Name: "OS", Kind: jobs.KindOS, TargetID: tid, Action: "update", Subject: "host", Trust: jobs.TrustManual, State: jobs.Preview, LastRun: now, LastOK: true, Finished: now}); err != nil {
		t.Fatal(err)
	}
	if got := st.LastUpdates(); !got[itoa(tid)].Equal(now) {
		t.Fatalf("the update of the machine itself: %v", got)
	}
}
