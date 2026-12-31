// Package jobs is the one model for everything Lighthouse does to a system: a patch hand-off, a
// container update, a Docker or Proxmox power action, a saved script. A Job says what to do to
// which target, when, with how much trust, and under which guardrails. The Engine moves a job
// through a small state machine and keeps its log.
//
// Nothing here runs unless a person asked for it. A job is created in the "preview" state, and
// only the web layer, after a password and a fresh authenticator code, may arm or run it.
package jobs

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// State is where a job is in its life.
type State string

const (
	Preview    State = "preview"     // built and shown, nothing has been done
	Armed      State = "armed"       // confirmed, waiting for its time (or for the engine to be free)
	Running    State = "running"     // the change is being made
	Verifying  State = "verifying"   // the change was made, the result is being checked
	Done       State = "done"        // finished and checked
	Failed     State = "failed"      // stopped with an error
	RolledBack State = "rolled_back" // the previous version was put back
	Skipped    State = "skipped"     // its time passed while Lighthouse could not run it
	Cancelled  State = "cancelled"   // a person (or an earlier failure in the same batch) stopped it
)

var allStates = []State{Preview, Armed, Running, Verifying, Done, Failed, RolledBack, Skipped, Cancelled}

// transitions is the whole state machine. A recurring job goes back to Armed after each run.
var transitions = map[State][]State{
	Preview:    {Armed, Running, Cancelled},
	Armed:      {Running, Skipped, Cancelled, Armed},
	Running:    {Verifying, Done, Failed, RolledBack},
	Verifying:  {Done, Failed, RolledBack},
	Done:       {Armed},
	Failed:     {Armed, RolledBack, Running},
	RolledBack: {Armed},
	Skipped:    {Armed},
	Cancelled:  {},
}

// CanMove reports whether a job may go from one state to another.
func CanMove(from, to State) bool {
	for _, s := range transitions[from] {
		if s == to {
			return true
		}
	}
	return false
}

// Terminal states end a one-off job. A recurring job leaves them again when it is re-armed.
func (s State) Terminal() bool {
	switch s {
	case Done, Failed, RolledBack, Skipped, Cancelled:
		return true
	}
	return false
}

// Live is true while the live job page should keep refreshing.
func (s State) Live() bool { return s == Running || s == Verifying }

// Valid reports whether s is a state this package knows.
func (s State) Valid() bool {
	for _, x := range allStates {
		if x == s {
			return true
		}
	}
	return false
}

// Kind says what sort of work a job does.
type Kind string

const (
	KindOS        Kind = "os"        // OS package update on a machine, by the systemd-run hand-off
	KindContainer Kind = "container" // docker compose pull and up for one service
	KindDocker    Kind = "docker"    // start, stop or restart a container (power)
	KindGuest     Kind = "guest"     // start, shut down or reboot a Proxmox VM or LXC (power)
	KindScript    Kind = "script"    // a saved shell script over SSH
)

func (k Kind) Valid() bool {
	switch k {
	case KindOS, KindContainer, KindDocker, KindGuest, KindScript:
		return true
	}
	return false
}

// Trust is how far Lighthouse may act on a system without a person typing its login.
type Trust string

const (
	TrustNotify    Trust = "notify"    // read-only: tell me about updates (the default)
	TrustManual    Trust = "manual"    // a person starts each update and types the login for it
	TrustArmed     Trust = "armed"     // the login is kept encrypted, so a confirmed job runs without retyping
	TrustScheduled Trust = "scheduled" // armed, and jobs may also run by themselves in a window
)

var trustRank = map[Trust]int{TrustNotify: 0, TrustManual: 1, TrustArmed: 2, TrustScheduled: 3}

// Valid reports whether t is one of the four levels.
func (t Trust) Valid() bool { _, ok := trustRank[t]; return ok }

// AtLeast reports whether t gives at least the powers of min.
func (t Trust) AtLeast(min Trust) bool { return trustRank[t] >= trustRank[min] }

// ParseTrust turns stored text into a level. Anything unknown is the safe default.
func ParseTrust(s string) Trust {
	if t := Trust(s); t.Valid() {
		return t
	}
	return TrustNotify
}

// Label is how the level is named in the interface.
func (t Trust) Label() string {
	switch t {
	case TrustManual:
		return "Manual"
	case TrustArmed:
		return "Armed"
	case TrustScheduled:
		return "Scheduled"
	}
	return "Notify only"
}

// Mode says when a job runs.
type Mode string

const (
	ModeNow    Mode = "now"    // as soon as it is confirmed
	ModeAt     Mode = "at"     // once, at a chosen time
	ModeWindow Mode = "window" // on chosen days, in a maintenance window
)

// When is the timing of a job.
type When struct {
	Mode Mode      `json:"mode"`
	At   time.Time `json:"at,omitempty"`   // ModeAt
	Days int       `json:"days,omitempty"` // ModeWindow: bit 0 = Sunday ... bit 6 = Saturday
	// MonthDay (ModeWindow) is a day of every month instead of Days; a shorter month uses its last day
	MonthDay int           `json:"month_day,omitempty"`
	Start    string        `json:"start,omitempty"`  // ModeWindow: HH:MM in the server's time zone
	Length   time.Duration `json:"length,omitempty"` // ModeWindow: how long after Start the job may still begin
}

// DefaultLength is how far past its start a scheduled run may still begin. Longer than this and the
// run is skipped rather than fired at a surprising moment.
const DefaultLength = 10 * time.Minute

// Window returns the allowed lateness for a run.
func (w When) Window() time.Duration {
	if w.Length > 0 {
		return w.Length
	}
	return DefaultLength
}

// Recurring is true for jobs that run again after each run.
func (w When) Recurring() bool { return w.Mode == ModeWindow }

// Validate checks a timing.
func (w When) Validate() error {
	switch w.Mode {
	case ModeNow:
	case ModeAt:
		if w.At.IsZero() {
			return errors.New("choose a time")
		}
	case ModeWindow:
		if w.MonthDay < 0 || w.MonthDay > 31 || (w.MonthDay == 0 && w.Days&0x7f == 0) {
			return errors.New("choose at least one day")
		}
		if t, err := time.Parse("15:04", w.Start); err != nil || t.Format("15:04") != w.Start {
			return errors.New("the start time must look like 03:30")
		}
		if w.Length < 0 || w.Length > 8*time.Hour {
			return errors.New("a maintenance window can be at most 8 hours long")
		}
	default:
		return errors.New("unknown timing")
	}
	return nil
}

// NextDue is the first moment after now that falls on one of the days (bit 0 = Sunday) at hh:mm local time.
func NextDue(now time.Time, days int, hhmm string) time.Time {
	var h, m int
	if _, err := fmt.Sscanf(hhmm, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		h, m = 0, 0
	}
	if days&0x7f == 0 {
		return time.Time{}
	}
	for i := 0; i <= 7; i++ {
		d := now.AddDate(0, 0, i)
		c := time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, now.Location())
		if days&(1<<uint(c.Weekday())) != 0 && c.After(now) {
			return c
		}
	}
	return time.Time{}
}

// Next is when a timing is next due, strictly after now (zero if never).
func (w When) Next(now time.Time) time.Time {
	switch w.Mode {
	case ModeNow:
		return now
	case ModeAt:
		return w.At
	case ModeWindow:
		if w.MonthDay > 0 {
			return nextMonthDay(now, w.MonthDay, w.Start)
		}
		return NextDue(now, w.Days, w.Start)
	}
	return time.Time{}
}

func nextMonthDay(now time.Time, day int, hhmm string) time.Time {
	t, _ := time.Parse("15:04", hhmm)
	for i := 0; ; i++ {
		last := time.Date(now.Year(), now.Month()+time.Month(i)+1, 0, 0, 0, 0, 0, now.Location())
		if c := time.Date(last.Year(), last.Month(), min(day, last.Day()), t.Hour(), t.Minute(), 0, 0, now.Location()); c.After(now) {
			return c
		}
	}
}

// Upcoming is the next n runs after now.
func (w When) Upcoming(now time.Time, n int) (out []time.Time) {
	for w.Recurring() && len(out) < n {
		if now = w.Next(now); now.IsZero() {
			break
		}
		out = append(out, now)
	}
	if w.Mode == ModeAt {
		out = append(out, w.At)
	}
	return out
}

// Text is the timing in words, to follow "Restart web on Docker-VM ".
func (w When) Text() string {
	switch {
	case w.Mode == ModeAt:
		return "on " + w.At.Format("Mon 2 Jan 2006 at 15:04")
	case w.Mode != ModeWindow:
		return "now"
	case w.MonthDay > 28:
		return fmt.Sprintf("on day %d of every month, or its last day, at %s", w.MonthDay, w.Start)
	case w.MonthDay > 0:
		return fmt.Sprintf("on day %d of every month at %s", w.MonthDay, w.Start)
	case w.Days&0x7f == 0x7f:
		return "every day at " + w.Start
	}
	var ds []string
	for i := 1; i <= 7; i++ { // Monday first
		if d := time.Weekday(i % 7); w.Days&(1<<d) != 0 {
			ds = append(ds, d.String())
		}
	}
	days := strings.Join(ds, ", ")
	if n := len(ds); n > 1 {
		days = strings.Join(ds[:n-1], ", ") + " and " + ds[n-1]
	}
	return "every " + days + " at " + w.Start
}

// Guardrails are the safety checks around a job. The zero value switches nothing extra on.
type Guardrails struct {
	DiskCheck    bool `json:"disk_check,omitempty"`    // refuse to start when the machine is nearly out of space
	MinFreeMB    int  `json:"min_free_mb,omitempty"`   // default 2048
	BackupHours  int  `json:"backup_hours,omitempty"`  // require a successful Proxmox backup newer than this (0 = off)
	HealthCheck  bool `json:"health_check,omitempty"`  // check the service is running and healthy afterwards
	Snapshot     bool `json:"snapshot,omitempty"`      // take a Proxmox snapshot of the guest first
	AutoRollback bool `json:"auto_rollback,omitempty"` // put the old image back when the health check fails
}

// DefaultMinFreeMB is the free space a machine needs before an update starts.
const DefaultMinFreeMB = 2048

// Job is one thing to do.
type Job struct {
	ID       int64
	Name     string
	Kind     Kind
	TargetID int64
	// TargetKind says what the job runs on: host, vm, lxc or container (or "system" for older jobs); TargetID is the
	// system that holds it.
	TargetKind string
	Action     string // update, restart, start, stop, shutdown, reboot, run ...
	Subject    string // container name, VMID, script name ...
	Node       string // Proxmox node (guest jobs)
	CType      string // qemu or lxc (guest jobs)
	Label      string // one line a person can read
	Params     map[string]string
	When       When
	Trust      Trust
	Guard      Guardrails
	State      State
	Paused     bool // a recurring job that a person paused
	Actor      string
	Batch      string // jobs confirmed together share one batch id
	Rank       int    // run order inside a batch or a window (databases last)

	Next     time.Time
	LastRun  time.Time
	LastOK   bool
	LastMsg  string
	Created  time.Time
	Updated  time.Time
	Finished time.Time
}

// Waiting is true for an update confirmed for now whose turn has not come yet.
func (j *Job) Waiting() bool { return j.State == Armed && j.When.Mode == ModeNow }

// P returns a parameter, or "" when it is not set.
func (j *Job) P(k string) string {
	if j.Params == nil {
		return ""
	}
	return j.Params[k]
}

// Set stores a parameter.
func (j *Job) Set(k, v string) {
	if j.Params == nil {
		j.Params = map[string]string{}
	}
	j.Params[k] = v
}

var kindActions = map[Kind][]string{
	KindOS:        {"update"},
	KindContainer: {"update", "rollback"},
	KindDocker:    {"restart", "start", "stop"},
	KindGuest:     {"start", "shutdown", "reboot"},
	KindScript:    {"run"},
}

// Validate checks that a job is well formed before it is stored.
func (j *Job) Validate() error {
	if !j.Kind.Valid() {
		return errors.New("unknown job kind")
	}
	ok := false
	for _, a := range kindActions[j.Kind] {
		ok = ok || a == j.Action
	}
	if !ok {
		return fmt.Errorf("%q is not an action for a %s job", j.Action, j.Kind)
	}
	if j.TargetID == 0 {
		return errors.New("a job needs a system")
	}
	if !j.State.Valid() {
		return errors.New("unknown state")
	}
	if !j.Trust.Valid() {
		return errors.New("unknown trust level")
	}
	if err := j.When.Validate(); err != nil {
		return err
	}
	if j.When.Mode == ModeWindow && !j.Trust.AtLeast(TrustScheduled) && j.Kind != KindDocker && j.Kind != KindGuest && j.Kind != KindScript {
		// Updates that run by themselves need the Scheduled level. The old power and script
		// schedules keep working as before: they have their own opt-ins and in-memory logins.
		return errors.New("running updates by themselves needs the Scheduled trust level on that system")
	}
	if len(j.Name) > 120 || len(j.Label) > 300 {
		return errors.New("name or label too long")
	}
	return nil
}

// Move changes the state if the state machine allows it.
func (j *Job) Move(to State) error {
	if !CanMove(j.State, to) {
		return fmt.Errorf("a job that is %s cannot become %s", j.State, to)
	}
	j.State = to
	return nil
}

var (
	dbRe  = regexp.MustCompile(`(?i)(^|[/:._-])(postgres(ql)?|postgis|timescale(db)?|mariadb|mysql|percona|mongo(db)?|redis|valkey|keydb|memcached|influx(db)?|clickhouse|cockroach(db)?|couch(db|base)|cassandra|elasticsearch|opensearch|etcd|rabbitmq|nats|sqlite|neo4j|surreal(db)?)([/:._-]|$)`)
	dnsRe = regexp.MustCompile(`(?i)(pi-?hole|adguard(home)?|unbound|coredns|technitium|dnsmasq|bind9?|powerdns|blocky|knot|nsd)`)
)

// Class is what a container is for, judged from its image and name.
type Class string

const (
	ClassApp   Class = "app"
	ClassDB    Class = "database"
	ClassDNS   Class = "dns"
	ClassProxy Class = "proxy" // the Docker socket proxy: the other containers are updated through it
	ClassAuto  Class = ""
)

// Classify looks at an image reference and a container name.
func Classify(image, name string) Class {
	base := image
	if i := strings.LastIndex(base, ":"); i > strings.LastIndex(base, "/") {
		base = base[:i]
	}
	switch {
	case dnsRe.MatchString(base) || dnsRe.MatchString(name):
		return ClassDNS
	case dbRe.MatchString(base) || dbRe.MatchString(name):
		return ClassDB
	}
	return ClassApp
}

// Policy says whether a container may be updated without a person starting it.
type Policy string

const (
	PolicyAuto   Policy = "auto"   // included in "update all" and in scheduled windows
	PolicyManual Policy = "manual" // only when a person presses Update now on it
	PolicyNever  Policy = "never"  // never touched by Lighthouse
)

func (p Policy) Valid() bool { return p == PolicyAuto || p == PolicyManual || p == PolicyNever }

// DefaultPolicy is what a container gets when nobody chose: databases and DNS are never automatic,
// and everything else waits for a person.
func DefaultPolicy(c Class) Policy {
	if c == ClassDB || c == ClassDNS {
		return PolicyNever
	}
	return PolicyManual
}

// Order sorts jobs in place into the order they should run: containers with databases and then the Docker proxy last, then the machines
// under them, Proxmox after its guests, and the machine Lighthouse itself runs on at the very end, because its
// update can restart Lighthouse. Then by name, so the order is stable. It also sets Rank.
func Order(js []*Job) {
	for _, j := range js {
		switch {
		case j.P("self") == "1":
			j.Rank = 6
		case j.Kind == KindOS && j.P("mode") == "proxmox":
			j.Rank = 5
		case j.Kind == KindOS:
			j.Rank = 4
		case j.P("class") == string(ClassProxy):
			j.Rank = 3
		case j.P("class") == string(ClassDB):
			j.Rank = 2
		case j.P("class") == string(ClassDNS):
			j.Rank = 1
		default:
			j.Rank = 0
		}
	}
	sort.SliceStable(js, func(a, b int) bool {
		if js[a].Rank != js[b].Rank {
			return js[a].Rank < js[b].Rank
		}
		return js[a].Name < js[b].Name
	})
}

// Allows says, in plain words, what a mode permits. It is shown before a mode is saved.
func (t Trust) Allows() []string {
	switch t {
	case TrustManual:
		return []string{
			"You press Update now. Lighthouse first shows the exact commands, then runs them once.",
			"You type the SSH login for each update. It is kept in memory for that job only and never stored.",
			"Nothing runs by itself, and nothing runs without you pressing a button.",
		}
	case TrustArmed:
		return []string{
			"Everything in Manual, but the SSH login is stored encrypted, so Update now does not ask for it each time.",
			"You can arm a one-off update for a later time. The machine or Lighthouse then runs it without you.",
			"Use a dedicated user with a sudoers allowlist, not root. See the setup shown on this page.",
			"Nothing recurs. Every update still starts from a button or from a job you armed.",
		}
	case TrustScheduled:
		return []string{
			"Everything in Armed, plus maintenance windows you set: updates run on their own, in the window, for containers whose policy is Auto.",
			"Containers set to Manual or Never are never touched by a window. Databases and DNS default to Never.",
			"One job runs at a time, databases last. The first failure stops the run and sends an alert. A run more than the window late is skipped.",
		}
	}
	return []string{"Lighthouse only watches. It checks for updates and tells you about them.", "It changes nothing on this system: no commands, no logins, no jobs."}
}

// NeedsStepUp is true for the modes that let Lighthouse act without being asked each time. Switching
// to them needs the password and a fresh authenticator code.
func (t Trust) NeedsStepUp() bool { return t == TrustArmed || t == TrustScheduled }

// Allows says what a container policy permits.
func (p Policy) Allows() string {
	switch p {
	case PolicyAuto:
		return "Lighthouse may update this container, including by itself when automatic updates are on."
	case PolicyNever:
		return "Lighthouse will not update this container, not even from Update now, until you allow it again. It still reports pending updates."
	}
	return "Lighthouse updates this container only when you press Update now on it."
}

// DefaultTargetKind says what a job of this kind runs on, for jobs created before the target picker.
func (j *Job) DefaultTargetKind() string {
	switch j.Kind {
	case KindDocker, KindContainer:
		return "container"
	case KindGuest:
		if j.CType == "lxc" {
			return "lxc"
		}
		return "vm"
	}
	return "host"
}
