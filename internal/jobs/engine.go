package jobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Store is what the engine needs from the database. The real one lives in internal/store.
type Store interface {
	Job(id int64) (*Job, error)
	SaveJob(j *Job) error
	AddLog(jobID int64, level, line string) error
	ActiveJobs() ([]*Job, error) // jobs in the armed, running or verifying state
	Audit(actor, action, detail string)
}

// Executor does the work of one kind of job. Each step returns an error to stop the job.
type Executor interface {
	// Precheck runs the guardrails (disk, backup, snapshot). Nothing has been changed yet.
	Precheck(ctx context.Context, j *Job, l *Log) error
	// Execute makes the change.
	Execute(ctx context.Context, j *Job, l *Log) error
	// Verify checks the change worked (the post-update health check).
	Verify(ctx context.Context, j *Job, l *Log) error
	// Rollback puts the previous version back. It returns ErrNoRollback when it cannot.
	Rollback(ctx context.Context, j *Job, l *Log) error
}

// ErrNoRollback is returned by an executor that cannot undo its job.
var ErrNoRollback = errors.New("this job cannot be rolled back")

// Resumer is an executor whose work goes on without Lighthouse, so its result can be looked up after a restart.
type Resumer interface {
	Resume(ctx context.Context, j *Job, l *Log) error
}

// ErrChanged means the job is no longer in the state the caller saw: it was started, cancelled or confirmed meanwhile.
var ErrChanged = errors.New("this job was started, changed or cancelled in the meantime")

// ErrBusy means another job is running: only one runs at a time.
var ErrBusy = errors.New("another job is running. Lighthouse runs one job at a time")

// Log is the live log of one job. Lines are saved as they are written, so the job page can show them.
type Log struct {
	st  Store
	id  int64
	now func() time.Time
}

// Printf adds an info line.
func (l *Log) Printf(format string, a ...any) { l.add("info", fmt.Sprintf(format, a...)) }

// Errorf adds an error line.
func (l *Log) Errorf(format string, a ...any) { l.add("error", fmt.Sprintf(format, a...)) }

// maxLines is how many lines of one output are stored: the store keeps no more than that for a job.
const maxLines = 2000

// Output adds the output of a command, one stored line per output line, trimmed. Of a very long one the end is kept.
func (l *Log) Output(out string) {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for _, ln := range lines[max(0, len(lines)-maxLines):] {
		if ln = strings.TrimRight(ln, " \t\r"); ln != "" {
			l.add("out", ln)
		}
	}
}

func (l *Log) add(level, line string) {
	line = Redact(line)
	if len(line) > 2000 {
		line = line[:2000] + "…"
	}
	if l.st != nil {
		l.st.AddLog(l.id, level, line)
	}
}

// NewLog makes a log for tests and for executors that run outside the engine.
func NewLog(st Store, id int64) *Log { return &Log{st: st, id: id, now: time.Now} }

// Engine runs jobs. It runs one at a time.
type Engine struct {
	Store     Store
	Now       func() time.Time
	Base      context.Context                          // jobs started from a web request run under this
	After     func(j Job)                              // optional: called once a job has finished, whatever the outcome
	Hold      func(ctx context.Context, j *Job) string // optional: why a due job must not run now, or nothing
	Explain   func(err error) string                   // optional: turns a failure into words a person can act on (login refused, sudo asked for a password ...)
	Before    func(j *Job)                             // optional: called when a job's outcome is decided, before its state is saved (wipes the typed login)
	executors map[Kind]Executor
	sem       chan struct{}
	changing  sync.Mutex // held while a job is read, decided on and saved, so two decisions cannot overwrite each other
	mu        sync.Mutex
	current   int64 // the running job, 0 when idle
}

// NewEngine returns an engine with no executors.
func NewEngine(st Store) *Engine {
	return &Engine{Store: st, Now: time.Now, Base: context.Background(), executors: map[Kind]Executor{}, sem: make(chan struct{}, 1)}
}

// Register sets the executor for a kind of job.
func (e *Engine) Register(k Kind, x Executor) { e.executors[k] = x }

// Current is the id of the job that is running now, or 0.
func (e *Engine) Current() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.current
}

func (e *Engine) acquire() bool {
	select {
	case e.sem <- struct{}{}:
		return true
	default:
		return false
	}
}

func (e *Engine) release() {
	e.setCurrent(0)
	<-e.sem
}

func (e *Engine) setCurrent(id int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.current = id
}

// Change reads a job, lets f decide on what it is now, and saves it, with no other decision in between.
func (e *Engine) Change(id int64, f func(*Job) error) (*Job, error) {
	e.changing.Lock()
	defer e.changing.Unlock()
	j, err := e.Store.Job(id)
	if err != nil {
		return nil, err
	}
	if err := f(j); err != nil {
		return nil, err
	}
	return j, e.Store.SaveJob(j)
}

func (e *Engine) logOf(id int64) *Log { return &Log{st: e.Store, id: id, now: e.Now} }

// Arm confirms a previewed job: it will run at its time, or for an update now, when its turn comes (Run).
// The caller has already checked the person. ErrChanged means that it was confirmed or cancelled before.
func (e *Engine) Arm(j *Job, actor string) error {
	if err := j.Validate(); err != nil {
		return err
	}
	was := j.State
	if _, err := e.Change(j.ID, func(cur *Job) error {
		if cur.State != was {
			return ErrChanged
		}
		if err := j.Move(Armed); err != nil {
			return err
		}
		j.Actor, j.Next = actor, time.Time{}
		if j.When.Mode != ModeNow {
			j.Next = j.When.Next(e.Now())
		}
		*cur = *j
		return nil
	}); err != nil {
		return err
	}
	if j.Waiting() {
		e.Store.AddLog(j.ID, "info", "Confirmed by "+actor+". It starts when its turn comes.")
		return nil
	}
	e.Store.AddLog(j.ID, "info", "Armed by "+actor+".")
	e.Store.Audit(actor, "job-armed", j.Label)
	return nil
}

// Cancel stops a job that has not started, or a recurring job for good. A running job cannot be cancelled here.
func (e *Engine) Cancel(j *Job, actor, why string) error {
	if _, err := e.Change(j.ID, func(j *Job) error {
		if j.State.Live() {
			return errors.New("that job is running now and cannot be cancelled")
		}
		if err := j.Move(Cancelled); err != nil {
			return err
		}
		if e.Before != nil {
			e.Before(j)
		}
		j.Finished, j.Next = e.Now(), time.Time{}
		if why != "" {
			j.LastMsg = why
		}
		return nil
	}); err != nil {
		return err
	}
	e.Store.AddLog(j.ID, "info", "Cancelled by "+actor+". "+why)
	e.Store.Audit(actor, "job-cancelled", j.Label)
	return nil
}

// Run runs one job now, from the state preview (Update now), armed (its time came) or failed (retry).
// It returns ErrBusy when another job is running. The job's own outcome is in its state and log, and
// err is non-nil only when the job could not be started.
func (e *Engine) Run(ctx context.Context, id int64, actor string) error {
	if !e.acquire() {
		return ErrBusy
	}
	defer e.release()
	var x Executor
	j, err := e.Change(id, func(j *Job) error {
		if x = e.executors[j.Kind]; x == nil {
			return fmt.Errorf("no executor for %s jobs", j.Kind)
		}
		if err := j.Validate(); err != nil {
			return err
		}
		if actor == "" { // started by the clock, not by a person
			if j.State != Armed || j.Paused {
				return ErrChanged
			}
			if j.NeedsPowerProof() && !j.HasProof() {
				return ErrNoProof
			}
		} else {
			j.Actor = actor
		}
		j.LastRun, j.Finished = e.Now(), time.Time{}
		return j.Move(Running)
	})
	if err != nil {
		return err
	}
	e.setCurrent(j.ID)
	l := e.logOf(j.ID)
	l.Printf("Started: %s", j.Label)
	e.Store.Audit(who(j), "job-run", j.Label)
	e.drive(ctx, j, x, l)
	return nil
}

// drive takes a running job through checks, change, verification and, when allowed, rollback.
func (e *Engine) drive(ctx context.Context, j *Job, x Executor, l *Log) {
	fail := func(stage string, err error) {
		l.Errorf("%s failed: %v", stage, err)
		if j.Guard.AutoRollback && stage != "Checks" && j.Kind == KindContainer {
			l.Printf("Putting the previous version back (automatic rollback is on).")
			if rerr := x.Rollback(ctx, j, l); rerr == nil {
				e.finish(j, RolledBack, false, stage+" failed ("+err.Error()+"), previous version restored")
				return
			} else {
				l.Errorf("Rollback failed: %v", rerr)
			}
		}
		why := err.Error()
		if e.Explain != nil {
			why = e.Explain(err)
		}
		e.finish(j, Failed, false, why)
	}
	if err := x.Precheck(ctx, j, l); err != nil {
		fail("Checks", err)
		return
	}
	if err := x.Execute(ctx, j, l); err != nil {
		fail(strings.ToUpper(j.Action[:1])+j.Action[1:], err) // Update, Restart, Run...: an action is never empty here
		return
	}
	if j.State == Running && j.P("handoff") != "1" {
		if err := j.Move(Verifying); err == nil {
			e.Store.SaveJob(j)
			l.Printf("Checking the result.")
		}
		if err := x.Verify(ctx, j, l); err != nil {
			fail("Verification", err)
			return
		}
	}
	if j.P("handoff") == "1" {
		// The machine carries on by itself. The job stays running until Complete is called.
		e.Store.SaveJob(j)
		return
	}
	msg := "done"
	if r := j.P("result"); r != "" {
		msg = r
	}
	delete(j.Params, "result")
	e.finish(j, Done, true, msg)
}

// Complete ends a hand-off job that the machine has finished by itself.
func (e *Engine) Complete(j *Job, ok bool, msg string) {
	if j.State != Running && j.State != Verifying {
		return
	}
	l := e.logOf(j.ID)
	if ok {
		l.Printf("%s", msg)
		e.finish(j, Done, true, msg)
		return
	}
	l.Errorf("%s", msg)
	e.finish(j, Failed, false, msg)
}

// who is the actor for the audit log: a job that a schedule made runs by itself, whoever set that up.
func who(j *Job) string {
	if j.P("by") == "schedule" {
		return "schedule"
	}
	return j.Actor
}

func (e *Engine) finish(j *Job, to State, ok bool, msg string) {
	if err := j.Move(to); err != nil {
		j.State = to // the executor decided; the state machine only guards the callers above it
	}
	j.LastOK, j.LastMsg, j.Finished = ok, clip(msg, 300), e.Now()
	delete(j.Params, "handoff") // a schedule that kept it would never be started again
	delete(j.Params, "ends")
	l := e.logOf(j.ID)
	switch to {
	case Done:
		l.Printf("Finished.")
		e.Store.Audit(who(j), "job-done", j.Label+": "+j.LastMsg)
	case RolledBack:
		l.Printf("Rolled back.")
		e.Store.Audit(who(j), "job-rolled-back", j.Label)
	default:
		e.Store.Audit(who(j), "job-"+string(to), j.Label+": "+j.LastMsg)
	}
	if j.When.Recurring() {
		j.State = Armed // a recurring job waits for its next window (a paused one waits to be resumed)
		j.Next = time.Time{}
		if !j.Paused {
			j.Next = j.When.Next(e.Now())
		}
	}
	if e.Before != nil && !j.When.Recurring() {
		e.Before(j) // the typed login is gone before anything can read the job as finished
	}
	e.Store.SaveJob(j)
	if e.After != nil {
		e.After(*j)
	}
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// Rollback puts the previous version of a failed or finished container update back.
func (e *Engine) Rollback(ctx context.Context, id int64, actor string) error {
	if !e.acquire() {
		return ErrBusy
	}
	defer e.release()
	j, err := e.Store.Job(id)
	if err != nil {
		return err
	}
	x := e.executors[j.Kind]
	if x == nil {
		return fmt.Errorf("no executor for %s jobs", j.Kind)
	}
	if j.State != Failed && j.State != Done {
		return fmt.Errorf("a job that is %s cannot be rolled back", j.State)
	}
	e.setCurrent(j.ID)
	l := e.logOf(j.ID)
	l.Printf("Rolling back, asked by %s.", actor)
	e.Store.Audit(actor, "job-rollback", j.Label)
	if err := x.Rollback(ctx, j, l); err != nil {
		l.Errorf("Rollback failed: %v", err)
		e.Store.Audit(actor, "job-rollback-failed", j.Label+": "+err.Error())
		return err
	}
	j.State = RolledBack
	j.LastOK, j.LastMsg, j.Finished = false, "rolled back by "+actor, e.Now()
	e.Store.Audit(actor, "job-rolled-back", j.Label)
	l.Printf("Rolled back.")
	if e.Before != nil {
		e.Before(j)
	}
	err = e.Store.SaveJob(j)
	if e.After != nil {
		e.After(*j) // what is installed has changed again, so the system is checked again
	}
	return err
}

// Recover is called once at start-up. A job that was running when Lighthouse stopped cannot be
// resumed: it is marked failed, except an OS hand-off: the machine went on by itself, so its result is
// looked up in the background (see Resumer). An update that waited for its turn is not started any more.
func (e *Engine) Recover() {
	js, err := e.Store.ActiveJobs()
	if err != nil {
		return
	}
	var away []*Job
	for _, j := range js {
		if j.Waiting() {
			e.skip(j, "Lighthouse restarted before its turn came, so it was not started")
		}
		if !j.State.Live() {
			continue
		}
		if j.P("handoff") == "1" {
			if _, ok := e.executors[j.Kind].(Resumer); ok {
				away = append(away, j)
			}
			continue
		}
		e.logOf(j.ID).Errorf("Lighthouse restarted while this was running, so the result is unknown. Check the system.")
		j.State, j.LastOK, j.LastMsg, j.Finished = Failed, false, "Lighthouse restarted while this was running", e.Now()
		if j.When.Recurring() {
			j.State, j.Next = Armed, time.Time{}
			if !j.Paused {
				j.Next = j.When.Next(e.Now())
			}
		}
		e.Store.SaveJob(j)
		e.Store.Audit(who(j), "job-failed", j.Label+": "+j.LastMsg)
	}
	if len(away) == 0 || !e.acquire() { // held until the results are known: nothing else may start on a busy machine
		return
	}
	e.setCurrent(away[0].ID)
	go func() {
		defer e.release()
		for _, j := range away {
			e.setCurrent(j.ID)
			if err := e.executors[j.Kind].(Resumer).Resume(e.Base, j, e.logOf(j.ID)); err != nil {
				e.Complete(j, false, err.Error())
			} else {
				e.Complete(j, true, "done")
			}
		}
	}()
}

// Tick starts every armed job whose time has come, one after another and in a safe order (databases
// last). A job more than its window late is skipped. When an update fails the rest of the updates in
// this tick are skipped too ("stop on first failure").
func (e *Engine) Tick(ctx context.Context) {
	js, err := e.Store.ActiveJobs()
	if err != nil {
		return
	}
	now := e.Now()
	var due []*Job
	for _, j := range js {
		if j.State != Armed || j.Paused || j.P("handoff") == "1" || j.Next.IsZero() || j.Next.After(now) {
			continue // a hand-off job is started by the timer on the machine, not by Lighthouse
		}
		due = append(due, j)
	}
	Order(due)
	stopped := false
	for _, was := range due {
		j, err := e.Store.Job(was.ID) // the jobs before it took their time: it may be cancelled, paused or moved by now
		if err != nil || j.State != Armed || j.Paused || !j.Next.Equal(was.Next) {
			continue
		}
		if now.Sub(j.Next) > j.When.Window() {
			e.skip(j, "Lighthouse was not running at "+j.Next.Format("15:04")+" and it is too late to run now")
			continue
		}
		update := j.Kind == KindOS || j.Kind == KindContainer
		if stopped && update {
			e.skip(j, "an earlier update in this run failed, so the rest were not started")
			continue
		}
		if e.Hold != nil {
			if why := e.Hold(ctx, j); why != "" {
				e.skip(j, why)
				continue
			}
		}
		if err := e.Run(ctx, j.ID, ""); err != nil {
			if errors.Is(err, ErrBusy) {
				return // try again at the next tick, while still inside the window
			}
			e.skip(j, err.Error())
			continue
		}
		if after, err := e.Store.Job(j.ID); err == nil && update && !after.LastOK {
			stopped = true
		}
	}
}

// SkipDue skips every armed job whose time is up to now, so that a restored backup does not repeat one that already ran.
func (e *Engine) SkipDue(now time.Time, why string) error {
	js, err := e.Store.ActiveJobs()
	if err != nil {
		return err
	}
	for _, j := range js {
		if j.State == Armed && j.P("handoff") != "1" && !j.Next.IsZero() && !j.Next.After(now) {
			e.skip(j, why)
		}
	}
	return nil
}

func (e *Engine) skip(j *Job, why string) {
	if _, err := e.Change(j.ID, func(j *Job) error {
		if j.State != Armed || j.Paused {
			return ErrChanged // cancelled or switched off meanwhile: that stands
		}
		now := e.Now()
		j.LastRun, j.LastOK, j.LastMsg = now, false, clip("skipped: "+why, 300)
		if j.When.Recurring() {
			j.Next = j.When.Next(now)
			return nil
		}
		if e.Before != nil {
			e.Before(j)
		}
		j.State, j.Finished, j.Next = Skipped, now, time.Time{}
		return nil
	}); err != nil {
		return
	}
	e.logOf(j.ID).Printf("Skipped: %s", why)
	by := who(j)
	if by == "schedule" {
		by += ":" + j.Name
	}
	e.Store.Audit(by, "task-skipped", j.Label+": "+why)
}

// Reconcile moves the hand-off jobs of older versions along, which a timer on the machine starts and not the
// engine: once its start time has passed a job is running. Nobody looks at its result, so once its end time
// has passed it ends as not known. An update that the engine is following is left alone.
func (e *Engine) Reconcile() {
	js, err := e.Store.ActiveJobs()
	if err != nil {
		return
	}
	now := e.Now()
	for _, j := range js {
		if j.P("handoff") != "1" || j.ID == e.Current() {
			continue
		}
		if j.State == Armed && !j.When.At.IsZero() && !now.Before(j.When.At) {
			if g, err := e.Change(j.ID, func(j *Job) error { j.LastRun = j.When.At; return j.Move(Running) }); err == nil {
				j = g
				e.Store.AddLog(j.ID, "info", "The timer on the machine started the job.")
			}
		}
		ends, err := time.Parse(time.RFC3339, j.P("ends"))
		if err != nil {
			ends = j.LastRun.Add(2 * time.Hour)
		}
		if j.State == Running && !now.Before(ends) {
			e.Complete(j, false, "the machine ran this by itself and Lighthouse did not see the result. Look at the system")
		}
	}
}
