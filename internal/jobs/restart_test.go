package jobs

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestOrderPutsHostsAfterContainersAndOwnMachineLast(t *testing.T) {
	mk := func(n string, k Kind, p map[string]string) *Job { return &Job{Name: n, Kind: k, Params: p} }
	js := []*Job{
		mk("a-own", KindOS, map[string]string{"mode": "debian", "self": "1"}),
		mk("b-pve", KindOS, map[string]string{"mode": "proxmox"}),
		mk("c-vm", KindOS, map[string]string{"mode": "debian"}),
		mk("d-db", KindContainer, map[string]string{"class": string(ClassDB)}),
		mk("e-app", KindContainer, nil),
	}
	Order(js)
	var got []string
	for _, j := range js {
		got = append(got, j.Name)
	}
	if s := strings.Join(got, " "); s != "e-app d-db c-vm b-pve a-own" {
		t.Fatal(s)
	}
}

// The person cancels a job while the clock is busy with an earlier one of the same time.
func TestCancelledWhileWaitingStaysCancelled(t *testing.T) {
	for _, mode := range []Mode{ModeAt, ModeWindow} {
		m := newMem()
		e := NewEngine(m)
		now := time.Date(2026, 12, 20, 3, 0, 5, 0, time.UTC)
		e.Now = func() time.Time { return now }
		mk := func(n string) *Job {
			j := newJob(m, KindContainer, n, Armed)
			j.Trust = TrustScheduled
			j.When = When{Mode: mode, At: now, Days: 0x7f, Start: "03:00"}
			j.Next = now.Add(-5 * time.Second)
			m.SaveJob(j)
			return j
		}
		mk("a")
		b := mk("b")
		e.Register(KindContainer, hookExec{func(j *Job) {
			if j.Subject == "b" {
				t.Error("the cancelled job ran")
			}
			if err := e.Cancel(b, "f", ""); err != nil {
				t.Error(err)
			}
		}})
		e.Tick(context.Background())
		if g, _ := m.Job(b.ID); g.State != Cancelled {
			t.Errorf("%s: a cancelled job became %s", mode, g.State)
		}
	}
}

type hookExec struct{ f func(*Job) }

func (h hookExec) Precheck(context.Context, *Job, *Log) error       { return nil }
func (h hookExec) Execute(_ context.Context, j *Job, _ *Log) error  { h.f(j); return nil }
func (h hookExec) Verify(context.Context, *Job, *Log) error         { return nil }
func (h hookExec) Rollback(_ context.Context, _ *Job, _ *Log) error { return ErrNoRollback }

// A page opened before the job started holds an old copy of it.
func TestCancelWithAnOldCopyDoesNotStopARunningJob(t *testing.T) {
	m := newMem()
	e := NewEngine(m)
	old := newJob(m, KindContainer, "a", Armed)
	run, _ := m.Job(old.ID)
	run.State = Running
	m.SaveJob(run)
	if e.Cancel(old, "f", "") == nil {
		t.Fatal("cancelled a running job")
	}
	if g, _ := m.Job(old.ID); g.State != Running {
		t.Fatal(g.State)
	}
}

func TestSecondConfirmIsRefused(t *testing.T) {
	m := newMem()
	e := NewEngine(m)
	j := newJob(m, KindContainer, "a", Preview)
	one, _ := m.Job(j.ID)
	two, _ := m.Job(j.ID)
	if err := e.Arm(one, "f"); err != nil {
		t.Fatal(err)
	}
	if e.Arm(two, "f") == nil {
		t.Fatal("one update was confirmed twice")
	}
	if g, _ := m.Job(j.ID); g.State != Armed || !g.Next.IsZero() {
		t.Fatalf("an update for now waits for its batch, not for the clock: %s %v", g.State, g.Next)
	}
}

func TestRecoverLeavesNothingStuck(t *testing.T) {
	m := newMem()
	e := NewEngine(m)
	win := When{Mode: ModeWindow, Days: 0x7f, Start: "03:00"}
	waiting := newJob(m, KindContainer, "waiting", Armed) // confirmed, its turn had not come
	paused := newJob(m, KindDocker, "paused", Running)
	paused.When, paused.Paused = win, true
	m.SaveJob(paused)
	e.Recover()
	if g, _ := m.Job(waiting.ID); g.State != Skipped || !strings.Contains(g.LastMsg, "restarted") {
		t.Errorf("waiting job: %s %q", g.State, g.LastMsg)
	}
	if g, _ := m.Job(paused.ID); g.State != Armed || !g.Next.IsZero() {
		t.Errorf("a paused schedule must stay a schedule: %s", g.State)
	}
}
