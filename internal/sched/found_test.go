package sched

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

const webPending = "web: newer image behind nginx:1.27"

func foundEnv(t *testing.T, w Window) *uenv {
	u := scheduledEnv(t)
	w.On, w.Found = true, true
	u.setWindow(t, w)
	u.reply = func(cmd string) (string, error) {
		if strings.Contains(cmd, "'df'") {
			return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 100000000 5000000 95000000 5% /\n", nil
		}
		if strings.Contains(cmd, "'up'") {
			u.ctrs = []map[string]any{composeCtr("running", "Up 3 seconds (healthy)", "sha256:"+strings.Repeat("b", 64))}
		}
		return "", nil
	}
	return u
}

func (u *uenv) found(t *testing.T, partial bool, pending ...string) []*jobs.Job {
	if err := u.s.ArmFound(context.Background(), u.tid, pending, partial); err != nil {
		t.Fatal(err)
	}
	js, _ := u.st.ActiveJobs()
	return js
}

func TestAFoundUpdateInstallsItself(t *testing.T) {
	u := foundEnv(t, Window{Containers: true})
	if js := u.found(t, false, webPending); len(js) != 0 {
		t.Fatal("a container nobody allowed must wait for a person")
	}
	u.st.SetContainerPolicy(u.tid, "web", jobs.PolicyAuto)
	js := u.found(t, false, webPending)
	if len(js) != 1 || js[0].Subject != "web" || js[0].Trust != jobs.TrustScheduled || js[0].When.Mode != jobs.ModeAt {
		t.Fatalf("%+v", js)
	}
	if again := u.found(t, false, webPending); len(again) != 1 {
		t.Fatal("one update, one job")
	}
	u.s.Tick(context.Background())
	if j, _ := u.st.Job(js[0].ID); j.State != jobs.Done || len(u.cmds) < 2 {
		t.Fatalf("%s %q %v", j.State, j.LastMsg, u.cmds)
	}
	// the next one arrives after this one is gone from the list
	u.found(t, false)
	if js = u.found(t, false, webPending); len(js) != 1 {
		t.Fatal("the next update must be installed too")
	}
}

func TestAFailedAutomaticUpdateIsNotTriedForever(t *testing.T) {
	u := foundEnv(t, Window{Containers: true})
	u.st.SetContainerPolicy(u.tid, "web", jobs.PolicyAuto)
	u.reply = func(cmd string) (string, error) { return "", context.DeadlineExceeded }
	told := 0
	u.st.OnAudit = func(a store.AuditRow) {
		if a.Action == "job-failed" && a.Actor == "schedule" {
			told++
		}
	}
	js := u.found(t, false, webPending)
	u.s.Tick(context.Background())
	if j, _ := u.st.Job(js[0].ID); j.LastOK || told != 1 {
		t.Fatalf("a failure is told once: %v %d", j.LastOK, told)
	}
	for _, partial := range []bool{false, true} {
		if js = u.found(t, partial, webPending); len(js) != 0 {
			t.Fatal("the same update must not be tried again by itself")
		}
	}
	u.found(t, true) // a check that could not see everything says nothing about what is gone
	if js = u.found(t, false, webPending); len(js) != 0 {
		t.Fatal("a partial check must not forget what was tried")
	}
}

func TestASkippedAutomaticUpdateIsPickedUpAgain(t *testing.T) {
	u := foundEnv(t, Window{Containers: true})
	u.st.SetContainerPolicy(u.tid, "web", jobs.PolicyAuto)
	js := u.found(t, false, webPending)
	u.now = u.now.Add(24 * time.Hour) // Lighthouse was off
	u.s.Tick(context.Background())
	if j, _ := u.st.Job(js[0].ID); j.State != jobs.Skipped {
		t.Fatal(j.State)
	}
	if js = u.found(t, false, webPending); len(js) != 1 {
		t.Fatal("it never ran, so the next check tries it")
	}
}

func TestFoundUpdatesStopWhenTheyAreSwitchedOff(t *testing.T) {
	u := foundEnv(t, Window{Containers: true})
	u.st.SetContainerPolicy(u.tid, "web", jobs.PolicyAuto)
	if js := u.found(t, false, webPending); len(js) != 1 {
		t.Fatal("armed")
	}
	tg, _ := u.st.Target(u.tid)
	u.s.SyncWindow(context.Background(), tg, "faith")
	if js, _ := u.st.ActiveJobs(); len(js) != 1 {
		t.Fatal("a sync must leave it alone while the option is on")
	}
	tg = u.setWindow(t, Window{})
	u.s.SyncWindow(context.Background(), tg, "faith")
	if js, _ := u.st.ActiveJobs(); len(js) != 0 {
		t.Fatal("switched off: nothing may stay armed")
	}
	if js := u.found(t, false, webPending); len(js) != 0 {
		t.Fatal("switched off: nothing may be armed")
	}
	u.setWindow(t, Window{On: true, Found: true, Containers: true})
	for _, m := range []jobs.Trust{jobs.TrustNotify, jobs.TrustManual, jobs.TrustArmed} {
		u.st.SetMode(u.tid, m)
		if js := u.found(t, false, webPending); len(js) != 0 {
			t.Fatalf("mode %s must not update by itself", m)
		}
	}
}

func TestWhatAPullCannotInstallIsLeftToAPerson(t *testing.T) {
	u := foundEnv(t, Window{Containers: true})
	u.st.SetContainerPolicy(u.tid, "web", jobs.PolicyAuto)
	for _, p := range []string{"web: 1.27.1 -> 1.28.0", webPending + " (manual only: read the release notes first)"} {
		if js := u.found(t, false, p); len(js) != 0 {
			t.Errorf("%s: a pull would not install this, so it would run for nothing", p)
		}
	}
}

func TestEveryContainerCanBeAllowedAtOnceExceptDatabasesAndDNS(t *testing.T) {
	u := foundEnv(t, Window{Containers: true, All: true})
	for name, want := range map[string]jobs.Policy{"web": jobs.PolicyAuto, "postgres": jobs.PolicyNever, "pihole": jobs.PolicyNever} {
		if p := u.st.ContainerPolicy(u.tid, name, name+":1"); p != want {
			t.Errorf("%s: %s", name, p)
		}
	}
	u.st.SetContainerPolicy(u.tid, "web", jobs.PolicyNever)
	if js := u.found(t, false, webPending); len(js) != 0 {
		t.Fatal("what a person switched off stays off")
	}
	u.setWindow(t, Window{})
	if p := u.st.ContainerPolicy(u.tid, "other", "other:1"); p != jobs.PolicyManual {
		t.Fatal("it ends with the option")
	}
}

func TestFoundSystemPackagesNeedTheHelperAndNeverReboot(t *testing.T) {
	u := foundEnv(t, Window{OS: true})
	id, _ := u.st.CreateTarget("box", "linux", map[string]string{"addr": "10.0.0.8", "patch_addr": "10.0.0.8", "patch_host_key": testHostKey, "mode": "scheduled", "win_on": "1", "win_found": "1", "win_os": "1"})
	u.tid = id
	if js := u.found(t, false, "curl 8.1 -> 8.2"); len(js) != 0 {
		t.Fatal("without the helper a saved login may not touch the operating system")
	}
	tg, _ := u.st.Target(id)
	tg.Config["helper"] = "1"
	u.st.UpdateTarget(id, tg.Name, tg.Config)
	js := u.found(t, false, "curl 8.1 -> 8.2")
	if len(js) != 1 || js[0].Kind != jobs.KindOS || js[0].P("reboot") != "never" {
		t.Fatalf("%+v", js)
	}
	x := osUpdate{u.s}
	if _, err := x.plan(js[0], tg); err != nil {
		t.Fatalf("the job must be able to run: %v", err)
	}
	js[0].State = jobs.Failed
	u.st.SaveJob(js[0])
	if js = u.found(t, false, "curl 8.1 -> 8.2"); len(js) != 0 {
		t.Fatal("not the same again")
	}
	if js = u.found(t, false, "curl 8.1 -> 8.2", "bash 5.1 -> 5.2"); len(js) != 1 {
		t.Fatal("a new package is a new update")
	}
}

func TestAOneOffWindowCanUpdateTheOperatingSystem(t *testing.T) {
	u := scheduledEnv(t)
	tg := u.setWindow(t, Window{On: true, Once: true, At: u.now.Add(time.Hour), Late: 10, OS: true})
	tg.Config["helper"] = "1"
	u.s.SyncWindow(context.Background(), tg, "faith")
	js, _ := u.st.ActiveJobs()
	if _, err := (osUpdate{u.s}).plan(js[0], tg); err != nil {
		t.Fatal(err)
	}
}

func TestFoundNeedsNoDayOrTime(t *testing.T) {
	if err := (Window{On: true, Found: true, OS: true}).Validate(time.Now()); err != nil {
		t.Fatal(err)
	}
	if (Window{On: true, Found: true}).Validate(time.Now()) == nil {
		t.Fatal("it still has to update something")
	}
}
