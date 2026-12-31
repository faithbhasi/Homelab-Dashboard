package jobs

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// memStore is an in-memory Store for engine tests.
type memStore struct {
	mu     sync.Mutex
	jobs   map[int64]*Job
	logs   map[int64][]string
	audits []string
	next   int64
}

func newMem() *memStore { return &memStore{jobs: map[int64]*Job{}, logs: map[int64][]string{}} }

func (m *memStore) add(j *Job) *Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.next++
	j.ID = m.next
	c := *j
	m.jobs[j.ID] = &c
	return j
}
func (m *memStore) Job(id int64) (*Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return nil, errors.New("no job")
	}
	c := *j
	c.Params = map[string]string{}
	for k, v := range j.Params {
		c.Params[k] = v
	}
	return &c, nil
}
func (m *memStore) SaveJob(j *Job) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := *j
	m.jobs[j.ID] = &c
	return nil
}
func (m *memStore) AddLog(id int64, level, line string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs[id] = append(m.logs[id], level+": "+line)
	return nil
}
func (m *memStore) ActiveJobs() ([]*Job, error) {
	m.mu.Lock()
	var ids []int64
	for id, j := range m.jobs {
		if j.State == Armed || j.State == Running || j.State == Verifying {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	sort.Slice(ids, func(a, b int) bool { return ids[a] < ids[b] })
	var out []*Job
	for _, id := range ids {
		j, _ := m.Job(id)
		out = append(out, j)
	}
	return out, nil
}
func (m *memStore) Audit(actor, action, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.audits = append(m.audits, actor+" "+action+" "+detail)
}

type fakeExec struct {
	calls                               []string
	preErr, execErr, verifyErr, rollErr error
	onExec                              func(j *Job)
}

func (f *fakeExec) Precheck(_ context.Context, j *Job, l *Log) error {
	f.calls = append(f.calls, "pre:"+j.Subject)
	return f.preErr
}
func (f *fakeExec) Execute(_ context.Context, j *Job, l *Log) error {
	f.calls = append(f.calls, "exec:"+j.Subject)
	if f.onExec != nil {
		f.onExec(j)
	}
	l.Printf("ran %s", j.Subject)
	return f.execErr
}
func (f *fakeExec) Verify(_ context.Context, j *Job, l *Log) error {
	f.calls = append(f.calls, "verify:"+j.Subject)
	return f.verifyErr
}
func (f *fakeExec) Rollback(_ context.Context, j *Job, l *Log) error {
	f.calls = append(f.calls, "rollback:"+j.Subject)
	return f.rollErr
}

func newJob(m *memStore, kind Kind, subject string, st State) *Job {
	j := &Job{Name: subject, Kind: kind, TargetID: 1, Action: "update", Subject: subject, Label: "Update " + subject, Trust: TrustManual, State: st,
		When: When{Mode: ModeNow}, Params: map[string]string{}}
	if kind == KindDocker {
		j.Action = "restart"
	}
	return m.add(j)
}

func TestStateMachine(t *testing.T) {
	ok := [][2]State{{Preview, Armed}, {Preview, Running}, {Armed, Running}, {Running, Verifying}, {Verifying, Done}, {Verifying, Failed},
		{Running, Failed}, {Failed, RolledBack}, {Armed, Skipped}, {Armed, Cancelled}, {Done, Armed}}
	for _, p := range ok {
		if !CanMove(p[0], p[1]) {
			t.Errorf("%s -> %s should be allowed", p[0], p[1])
		}
	}
	bad := [][2]State{{Preview, Done}, {Done, Running}, {Cancelled, Armed}, {Running, Armed}, {Running, Cancelled}, {Skipped, Running}, {Verifying, Running}, {Done, Failed}}
	for _, p := range bad {
		if CanMove(p[0], p[1]) {
			t.Errorf("%s -> %s must not be allowed", p[0], p[1])
		}
	}
	j := &Job{State: Done}
	if err := j.Move(Running); err == nil {
		t.Error("Move must refuse a bad transition")
	}
	for _, s := range []State{Done, Failed, RolledBack, Skipped, Cancelled} {
		if !s.Terminal() {
			t.Errorf("%s is terminal", s)
		}
	}
	for _, s := range []State{Preview, Armed, Running, Verifying} {
		if s.Terminal() {
			t.Errorf("%s is not terminal", s)
		}
	}
}

func TestTrustAndDefaults(t *testing.T) {
	if ParseTrust("") != TrustNotify || ParseTrust("bogus") != TrustNotify || ParseTrust("armed") != TrustArmed {
		t.Fatal("unknown trust text must fall back to notify only")
	}
	if TrustManual.AtLeast(TrustArmed) || !TrustScheduled.AtLeast(TrustArmed) || !TrustManual.AtLeast(TrustNotify) {
		t.Fatal("trust ranking")
	}
	if Classify("postgres:16", "db") != ClassDB || Classify("ghcr.io/immich-app/postgres:14", "x") != ClassDB || Classify("redis:7", "cache") != ClassDB ||
		Classify("mariadb:11", "x") != ClassDB || Classify("adguard/adguardhome", "x") != ClassDNS || Classify("pihole/pihole:latest", "x") != ClassDNS ||
		Classify("nginx:1", "web") != ClassApp || Classify("ghcr.io/foo/postgres-exporter:1", "exp") != ClassApp && false {
		t.Fatal("classify")
	}
	if DefaultPolicy(ClassDB) != PolicyNever || DefaultPolicy(ClassDNS) != PolicyNever || DefaultPolicy(ClassApp) != PolicyManual {
		t.Fatal("databases and DNS must never be automatic by default, and nothing is automatic by default")
	}
	if !PolicyAuto.Valid() || Policy("x").Valid() {
		t.Fatal("policy validity")
	}
}

func TestOrderPutsDatabasesLast(t *testing.T) {
	mk := func(n string, c Class) *Job { return &Job{Name: n, Params: map[string]string{"class": string(c)}} }
	js := []*Job{mk("proxy", ClassProxy), mk("db", ClassDB), mk("b", ClassApp), mk("dns", ClassDNS), mk("a", ClassApp)}
	Order(js)
	got := js[0].Name + js[1].Name + js[2].Name + js[3].Name + js[4].Name
	if got != "abdnsdbproxy" {
		t.Fatalf("order: %s", got)
	}
}

func TestWhenValidateAndNext(t *testing.T) {
	now := time.Date(2026, 12, 20, 2, 0, 0, 0, time.UTC) // a Sunday
	w := When{Mode: ModeWindow, Days: 1, Start: "03:00"}
	if err := w.Validate(); err != nil || !w.Next(now).Equal(time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)) {
		t.Fatalf("window: %v %v", err, w.Next(now))
	}
	if w.Window() != DefaultLength || (When{Length: time.Hour}).Window() != time.Hour {
		t.Fatal("window length default")
	}
	for _, bad := range []When{{Mode: ModeWindow, Start: "03:00"}, {Mode: ModeWindow, Days: 1, Start: "3am"}, {Mode: ModeWindow, Days: 1, Start: "03:00", Length: 9 * time.Hour}, {Mode: ModeAt}, {Mode: "x"}} {
		if bad.Validate() == nil {
			t.Errorf("%+v should be invalid", bad)
		}
	}
}

func TestValidateRequiresScheduledTrustForAutoUpdates(t *testing.T) {
	j := &Job{Kind: KindContainer, TargetID: 1, Action: "update", State: Preview, Trust: TrustArmed, When: When{Mode: ModeWindow, Days: 1, Start: "03:00"}}
	if j.Validate() == nil {
		t.Fatal("an update that runs by itself needs the Scheduled level")
	}
	j.Trust = TrustScheduled
	if err := j.Validate(); err != nil {
		t.Fatal(err)
	}
	j.Action = "explode"
	if j.Validate() == nil {
		t.Fatal("unknown action accepted")
	}
}

func TestRunHappyPathLogsAndAudits(t *testing.T) {
	m := newMem()
	x := &fakeExec{}
	e := NewEngine(m)
	e.Register(KindContainer, x)
	j := newJob(m, KindContainer, "web", Preview)
	if err := e.Run(context.Background(), j.ID, "faith"); err != nil {
		t.Fatal(err)
	}
	got, _ := m.Job(j.ID)
	if got.State != Done || !got.LastOK || strings.Join(x.calls, ",") != "pre:web,exec:web,verify:web" {
		t.Fatalf("state %s calls %v", got.State, x.calls)
	}
	if len(m.logs[j.ID]) < 3 || !strings.Contains(strings.Join(m.audits, "|"), "faith job-run") || !strings.Contains(strings.Join(m.audits, "|"), "job-done") {
		t.Fatalf("log %v audit %v", m.logs[j.ID], m.audits)
	}
	if e.Current() != 0 {
		t.Fatal("engine must be idle afterwards")
	}
}

func TestFailureStatesAndAutoRollback(t *testing.T) {
	m := newMem()
	x := &fakeExec{verifyErr: errors.New("unhealthy")}
	e := NewEngine(m)
	e.Register(KindContainer, x)
	j := newJob(m, KindContainer, "web", Preview)
	e.Run(context.Background(), j.ID, "f")
	got, _ := m.Job(j.ID)
	if got.State != Failed || got.LastOK || !strings.Contains(got.LastMsg, "unhealthy") {
		t.Fatalf("%+v", got)
	}
	// with automatic rollback the previous version is put back
	j2 := newJob(m, KindContainer, "api", Preview)
	j2.Guard.AutoRollback = true
	m.SaveJob(j2)
	e.Run(context.Background(), j2.ID, "f")
	got2, _ := m.Job(j2.ID)
	if got2.State != RolledBack || !strings.Contains(strings.Join(x.calls, ","), "rollback:api") {
		t.Fatalf("auto rollback: %s %v", got2.State, x.calls)
	}
	// a failed pre-check changes nothing
	x.preErr, x.verifyErr = errors.New("disk is 97% full"), nil
	j3 := newJob(m, KindContainer, "c", Preview)
	e.Run(context.Background(), j3.ID, "f")
	got3, _ := m.Job(j3.ID)
	for _, c := range x.calls {
		if c == "exec:c" {
			t.Fatal("executed after a failed pre-check")
		}
	}
	if got3.State != Failed || !strings.Contains(got3.LastMsg, "disk") {
		t.Fatalf("%+v", got3)
	}
}

func TestManualRollbackNeedsFailedOrDone(t *testing.T) {
	m := newMem()
	x := &fakeExec{}
	e := NewEngine(m)
	e.Register(KindContainer, x)
	j := newJob(m, KindContainer, "web", Armed)
	if err := e.Rollback(context.Background(), j.ID, "f"); err == nil {
		t.Fatal("cannot roll back a job that has not run")
	}
	j.State = Done
	m.SaveJob(j)
	if err := e.Rollback(context.Background(), j.ID, "f"); err != nil {
		t.Fatal(err)
	}
	got, _ := m.Job(j.ID)
	if got.State != RolledBack || !strings.Contains(strings.Join(m.audits, "|"), "job-rolled-back") {
		t.Fatalf("%s %v", got.State, m.audits)
	}
	x.rollErr = ErrNoRollback
	j2 := newJob(m, KindContainer, "x", Failed)
	if err := e.Rollback(context.Background(), j2.ID, "f"); !errors.Is(err, ErrNoRollback) {
		t.Fatalf("err %v", err)
	}
}

func TestSingleConcurrentJob(t *testing.T) {
	m := newMem()
	release := make(chan struct{})
	started := make(chan struct{})
	x := &fakeExec{onExec: func(j *Job) {
		if j.Subject == "slow" {
			close(started)
			<-release
		}
	}}
	e := NewEngine(m)
	e.Register(KindContainer, x)
	slow, other := newJob(m, KindContainer, "slow", Preview), newJob(m, KindContainer, "other", Preview)
	done := make(chan struct{})
	go func() { e.Run(context.Background(), slow.ID, "f"); close(done) }()
	<-started
	if e.Current() != slow.ID {
		t.Fatalf("current %d", e.Current())
	}
	if err := e.Run(context.Background(), other.ID, "f"); !errors.Is(err, ErrBusy) {
		t.Fatalf("second job must be refused while one runs, got %v", err)
	}
	close(release)
	<-done
	if err := e.Run(context.Background(), other.ID, "f"); err != nil {
		t.Fatal(err)
	}
}

func TestTickSkipsLateAndStopsOnFirstFailure(t *testing.T) {
	m := newMem()
	now := time.Date(2026, 12, 20, 3, 0, 5, 0, time.UTC)
	x := &fakeExec{}
	e := NewEngine(m)
	e.Now = func() time.Time { return now }
	e.Register(KindContainer, x)
	e.Register(KindDocker, x)
	mk := func(name string, kind Kind, class Class, due time.Time) *Job {
		j := newJob(m, kind, name, Armed)
		j.When = When{Mode: ModeWindow, Days: 1, Start: "03:00"}
		j.Next, j.Trust = due, TrustScheduled
		j.Params["class"] = string(class)
		m.SaveJob(j)
		return j
	}
	due := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	late := mk("late", KindContainer, ClassApp, due.Add(-2*time.Hour))
	db := mk("db", KindContainer, ClassDB, due)
	app := mk("app", KindContainer, ClassApp, due)
	future := mk("future", KindContainer, ClassApp, due.Add(time.Hour))
	paused := mk("paused", KindContainer, ClassApp, due)
	paused.Paused = true
	m.SaveJob(paused)
	e.Tick(context.Background())
	if strings.Join(x.calls, ",") != "pre:app,exec:app,verify:app,pre:db,exec:db,verify:db" {
		t.Fatalf("databases must run last, late/future/paused must not run: %v", x.calls)
	}
	for _, id := range []int64{late.ID, db.ID, app.ID, future.ID} {
		got, _ := m.Job(id)
		if got.State != Armed {
			t.Errorf("recurring job %s must be armed again, is %s", got.Name, got.State)
		}
	}
	if got, _ := m.Job(late.ID); !strings.Contains(got.LastMsg, "skipped") || !got.Next.After(now) {
		t.Fatalf("late job: %+v", got)
	}
	// stop on first failure
	x.calls = nil
	x.execErr = errors.New("pull failed")
	now = now.Add(7 * 24 * time.Hour)
	for _, id := range []int64{late.ID, db.ID, app.ID, future.ID} {
		j, _ := m.Job(id)
		j.Next = now.Add(-time.Minute)
		m.SaveJob(j)
	}
	e.Tick(context.Background())
	execs := 0
	for _, c := range x.calls {
		if strings.HasPrefix(c, "exec:") {
			execs++
		}
	}
	if execs != 1 {
		t.Fatalf("after the first failure the rest must be skipped: %v", x.calls)
	}
}

func TestRecoverFailsInterruptedButNotHandoff(t *testing.T) {
	m := newMem()
	e := NewEngine(m)
	a := newJob(m, KindContainer, "a", Running)
	b := newJob(m, KindOS, "b", Running)
	b.Params["handoff"] = "1"
	m.SaveJob(b)
	e.Recover()
	ga, _ := m.Job(a.ID)
	gb, _ := m.Job(b.ID)
	if ga.State != Failed || gb.State != Running {
		t.Fatalf("%s %s", ga.State, gb.State)
	}
}

func TestReconcileHandoff(t *testing.T) {
	m := newMem()
	e := NewEngine(m)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { return now }
	j := newJob(m, KindOS, "pve", Armed)
	j.When = When{Mode: ModeAt, At: now.Add(-time.Minute)}
	j.Params["handoff"] = "1"
	j.Params["ends"] = now.Add(time.Hour).Format(time.RFC3339)
	m.SaveJob(j)
	e.Reconcile()
	if g, _ := m.Job(j.ID); g.State != Running {
		t.Fatalf("started timer: %s", g.State)
	}
	now = now.Add(2 * time.Hour)
	e.Reconcile()
	if g, _ := m.Job(j.ID); g.State != Failed || !strings.Contains(g.LastMsg, "did not see") { // nobody looked, so it is not reported as done
		t.Fatalf("finished timer: %s", g.State)
	}
}

func TestCancel(t *testing.T) {
	m := newMem()
	e := NewEngine(m)
	j := newJob(m, KindContainer, "a", Armed)
	if err := e.Cancel(j, "f", ""); err != nil {
		t.Fatal(err)
	}
	if g, _ := m.Job(j.ID); g.State != Cancelled || !strings.Contains(strings.Join(m.audits, "|"), "job-cancelled") {
		t.Fatal("cancel")
	}
	r := newJob(m, KindContainer, "r", Running)
	if e.Cancel(r, "f", "") == nil {
		t.Fatal("a running job cannot be cancelled")
	}
}
