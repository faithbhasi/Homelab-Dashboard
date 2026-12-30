package sched

import (
	"context"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
)

// Lighthouse starts at 03:00:05, five seconds after the update was due.
func TestStartUpDoesNotDropARunThatIsDue(t *testing.T) {
	for _, once := range []bool{false, true} {
		u := scheduledEnv(t)
		due := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
		u.now = due.Add(-time.Hour)
		tg := u.setWindow(t, Window{On: true, OS: true, Once: once, At: due, Days: 0x7f, Start: "03:00", Late: 10})
		if err := u.s.SyncWindow(context.Background(), tg, "faith"); err != nil {
			t.Fatal(err)
		}
		u.now = due.Add(5 * time.Second)
		if err := u.s.SyncWindow(context.Background(), tg, "schedule"); err != nil {
			t.Fatal(err)
		}
		js, _ := u.st.ActiveJobs()
		if len(js) != 1 || !js[0].Next.Equal(due) {
			t.Fatalf("once=%v: the run that was due is gone: %+v", once, js)
		}
		// after it ran, a one-time run is not made again
		if once {
			js[0].State = jobs.Done
			u.st.SaveJob(js[0])
			u.s.SyncWindow(context.Background(), tg, "schedule")
			if js, _ := u.st.ActiveJobs(); len(js) != 0 {
				t.Fatal("a one-time run was armed again")
			}
		}
	}
}

// handedOff is an update the machine was busy with when Lighthouse stopped.
func (u *uenv) handedOff(recurring bool) *jobs.Job {
	j := &jobs.Job{Name: "OS update", Kind: jobs.KindOS, TargetID: u.tid, Action: "update", Subject: "VM", Label: "Update VM", Trust: jobs.TrustScheduled, State: jobs.Running,
		When: jobs.When{Mode: jobs.ModeNow}, LastRun: u.now, Params: map[string]string{"job_id": "0123abcd", "run_id": "0123abcd", "handoff": "1", "ends": time.Now().Add(time.Hour).Format(time.RFC3339)}}
	if recurring {
		j.When = jobs.When{Mode: jobs.ModeWindow, Days: 0x7f, Start: "03:00"}
	}
	u.st.SaveJob(j)
	return j
}

func (u *uenv) settled(t *testing.T, id int64) *jobs.Job {
	for i := 0; i < 400; i++ {
		if j, _ := u.st.Job(id); !j.State.Live() && u.s.Engine.Current() == 0 {
			return j
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the job is stuck")
	return nil
}

func TestRestartDuringAMachineUpdateLooksAtTheResult(t *testing.T) {
	for _, c := range []struct {
		log, active string
		recurring   bool
		want        jobs.State
		ok          bool
	}{
		{"== start\nUnpacking libfoo\n== done\n", "inactive", false, jobs.Done, true},
		{"== start\nE: broken\n", "failed", false, jobs.Failed, false},
		{"== start\n== rebooting\n", "inactive", false, jobs.Done, true},
		{"== start\n== done\n", "inactive", true, jobs.Armed, true},
	} {
		u := scheduledEnv(t)
		u.reply = func(cmd string) (string, error) {
			switch {
			case strings.Contains(cmd, "sudo"), strings.Contains(cmd, "systemd-run"):
				t.Errorf("looking must not change anything: %s", cmd)
			case strings.Contains(cmd, "tail"):
				if strings.Contains(cmd, "+1'") || strings.Contains(cmd, "+1 ") {
					return c.log, nil
				}
			case strings.Contains(cmd, "is-active"):
				return c.active + "\n", nil
			}
			return "", nil
		}
		j := u.handedOff(c.recurring)
		u.s.Engine.Recover()
		g := u.settled(t, j.ID)
		if g.State != c.want || g.LastOK != c.ok || g.P("handoff") != "" {
			t.Errorf("%q: %s ok=%v %q handoff=%q", c.log, g.State, g.LastOK, g.LastMsg, g.P("handoff"))
		}
		if c.recurring && g.Next.IsZero() {
			t.Error("the schedule has no next run")
		}
	}
}

func TestRestartWithoutALoginSaysTheResultIsNotKnown(t *testing.T) {
	u := usetup(t, jobs.TrustManual)
	j := u.handedOff(false)
	u.s.Engine.Recover()
	if g := u.settled(t, j.ID); g.State != jobs.Failed || !strings.Contains(g.LastMsg, "restarted") || !strings.Contains(g.LastMsg, "/var/log/updmon-0123abcd.log") {
		t.Fatalf("%s %q", g.State, g.LastMsg)
	}
}

// silentAfter answers everything but reads of the log.
type silentTail struct{ scriptedExec }

func (e silentTail) Root(ctx context.Context, cmd string) (string, error) {
	if strings.Contains(cmd, "tail -n") {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return e.scriptedExec.Root(ctx, cmd)
}

func TestMachineThatGoesSilentDoesNotHoldUpTheRest(t *testing.T) {
	u := usetup(t, jobs.TrustManual)
	was := osRead
	osRead = 30 * time.Millisecond
	defer func() { osRead = was }()
	tg, _ := u.st.Target(u.tid)
	p, _ := PlanOS(tg, patch.RebootNever, "0123abcd")
	j := &jobs.Job{Name: "OS update", Kind: jobs.KindOS, TargetID: u.tid, Action: "update", Subject: "VM", Label: "Update VM", Trust: jobs.TrustManual, State: jobs.Preview,
		When: jobs.When{Mode: jobs.ModeNow}, Params: map[string]string{"job_id": "0123abcd", "reboot": "never", "commands": p.Commands}}
	u.st.SaveJob(j)
	u.login(j)
	reply := func(cmd string) (string, error) {
		if strings.Contains(cmd, "systemd-run") {
			return "ok", nil
		}
		if strings.Contains(cmd, "list-timers") {
			return "updmon-0123abcd.timer", nil
		}
		return "", nil
	}
	u.s.Dial = func(context.Context, string, ssh.PublicKey, patch.Cred) (patch.Executor, error) {
		return silentTail{scriptedExec{&u.mu, &u.cmds, reply}}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	u.s.Engine.Run(ctx, j.ID, "faith")
	if ctx.Err() != nil {
		t.Fatal("the update never gave up on a silent machine")
	}
	if g, _ := u.st.Job(j.ID); g.State != jobs.Failed || !strings.Contains(g.LastMsg, "lost the connection") {
		t.Fatalf("%s %q", g.State, g.LastMsg)
	}
}

func TestOwnMachineIsMarkedSoThatItGoesLast(t *testing.T) {
	u := scheduledEnv(t)
	tg := u.setWindow(t, Window{On: true, OS: true, Days: 0x7f, Start: "05:00", Late: 10})
	self := func() string {
		if err := u.s.SyncWindow(context.Background(), tg, "faith"); err != nil {
			t.Fatal(err)
		}
		js, _ := u.st.ActiveJobs()
		return js[0].P("self")
	}
	if self() != "" {
		t.Fatal("another machine is not Lighthouse's own")
	}
	own := composeCtr("running", "Up", "sha256:x")
	own["Names"] = []string{"/lighthouse"}
	u.ctrs = append(u.ctrs, own)
	if self() != "1" {
		t.Fatal("the machine Lighthouse runs on is not marked")
	}
}
