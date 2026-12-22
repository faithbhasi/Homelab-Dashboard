package web

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// After a change (an update, a container or VM power action, a schedule run) the system is checked
// again so every page shows what is really still pending. All pages read the same stored result, so
// they all change together when the re-check ends. Until then the system is "checking": its rows say
// so and the pages keep reloading, including the gap between the change ending and the scan starting.

type rescanState struct {
	mu      sync.Mutex
	pending map[int64]int // systems with a re-check waiting or running
}

func (s *Server) beginRescan(tid int64) {
	s.rescan.mu.Lock()
	defer s.rescan.mu.Unlock()
	if s.rescan.pending == nil {
		s.rescan.pending = map[int64]int{}
	}
	s.rescan.pending[tid]++
}

func (s *Server) endRescan(tid int64) {
	s.rescan.mu.Lock()
	defer s.rescan.mu.Unlock()
	if s.rescan.pending[tid] <= 1 {
		delete(s.rescan.pending, tid)
		return
	}
	s.rescan.pending[tid]--
}

// Checking is true while a re-check of one system is waiting or running.
func (s *Server) Checking(tid int64) bool {
	s.rescan.mu.Lock()
	defer s.rescan.mu.Unlock()
	return s.rescan.pending[tid] > 0
}

// rescanPending is true while any re-check is waiting or running. It is its own flag, so the gap
// between a job ending and its scan starting cannot stop the pages from reloading.
func (s *Server) rescanPending() bool {
	s.rescan.mu.Lock()
	defer s.rescan.mu.Unlock()
	return len(s.rescan.pending) > 0
}

// busy is true while anything is running or about to change what the pages show: a check, a job, or
// a re-check that is still to come. Pages that show it reload until it is false.
func (s *Server) busy() bool {
	return s.Runner.Running() || s.Sched.Engine.Current() != 0 || s.rescanPending()
}

// How long to wait before the second re-check of a successful update, and how long to wait between
// tries when another scan is running.
var (
	rescanWait   = 3 * time.Second
	recheckAgain = time.Minute
)

func (s *Server) installRescan() {
	s.Sched.Engine.After = s.afterJob
	s.Runner.After = s.scanDockerOS
	s.Sched.Engine.Explain = sched.Plain // a failure is stored on the job in plain words and shown everywhere
	// the typed login is wiped as the outcome is decided, before the job can be read as finished
	s.Sched.Engine.Before = func(j *jobs.Job) { s.Vault.Wipe(sched.JobKey(j.ID)) }
}

// afterJob is called by the engine when a job has ended, whatever the outcome. The re-check is marked
// pending here, before the job is seen as finished by anything else.
func (s *Server) afterJob(j jobs.Job) {
	if j.TargetID == 0 {
		return
	}
	if j.Kind == jobs.KindOS && j.Action == "update" && j.State == jobs.Done {
		s.markOSUpdated(j.TargetID)
	}
	s.beginRescan(j.TargetID)
	go s.recheckAfter(j)
}

// osUpdatedTTL is how long a finished OS update counts as "up to date" for a system whose packages
// Lighthouse does not read (a Docker host). After that the update button comes back.
const osUpdatedTTL = 7 * 24 * time.Hour

func osUpdatedKey(tid int64) string { return "os_updated:" + strconv.FormatInt(tid, 10) }

// markOSUpdated remembers that an OS update finished on a system.
func (s *Server) markOSUpdated(tid int64) {
	s.Store.SetSetting(osUpdatedKey(tid), time.Now().Format(time.RFC3339))
}

// osUpdatedAt says when the last OS update finished, if that is recent enough to trust.
func (s *Server) osUpdatedAt(tid int64) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s.Store.Setting(osUpdatedKey(tid), ""))
	if err != nil || time.Since(t) > osUpdatedTTL {
		return time.Time{}, false
	}
	return t, true
}

// afterChange re-checks one system after a change made from a page (a container or VM power action).
func (s *Server) afterChange(tid int64, why string) {
	if tid == 0 {
		return
	}
	s.beginRescan(tid)
	go func() {
		defer s.endRescan(tid)
		s.scanFresh(tid, why, false)
	}()
}

// ReconcileHandoffs moves hand-off jobs along (see jobs.Reconcile) and re-checks the systems whose
// job the machine has just finished by itself.
func (s *Server) ReconcileHandoffs() {
	for _, j := range jobs.Reconcile(s.Store, time.Now()) {
		s.afterJob(*j)
	}
}

// scanFresh checks one system, waiting a little while another scan is running. With fresh set it
// ignores cached registry answers. It returns why the system could not be re-checked, or nil.
func (s *Server) scanFresh(tid int64, why string, fresh bool) error {
	ctx := context.Background()
	if fresh {
		ctx = checks.WithFresh(ctx)
	}
	var err error
	for i := 0; i < 20; i++ {
		_, err = s.Runner.ScanOne(ctx, why, tid)
		if !errors.Is(err, runner.ErrBusy) {
			break
		}
		time.Sleep(rescanWait)
	}
	if err != nil {
		return err
	}
	rs, _ := s.Store.Results()
	if r := rs[tid]; r != nil && !r.OK {
		return errors.New(r.Err)
	}
	return nil
}

// recheckAfter re-checks a system after a job, with cached registry data bypassed. After a success it
// checks once more about a minute later, which catches a registry that had not caught up.
func (s *Server) recheckAfter(j jobs.Job) {
	err := s.scanFresh(j.TargetID, "after job: "+j.Label, true)
	s.judge(j, err)
	s.endRescan(j.TargetID)
	if j.State != jobs.Done || err != nil {
		return
	}
	s.beginRescan(j.TargetID) // marked now, so the pages cannot miss it between the two
	time.AfterFunc(recheckAgain, func() {
		defer s.endRescan(j.TargetID)
		err := s.scanFresh(j.TargetID, "after job (again): "+j.Label, true)
		s.judge(j, err)
	})
}

// Words a job keeps about its re-check.
const (
	stillPendingPrefix = "updated, still pending: "
	recheckFailPrefix  = "could not re-check after the update: "
)

// judge writes what the re-check found onto the job: still pending (and why), could not re-check, or
// nothing when the item is gone.
func (s *Server) judge(done jobs.Job, err error) {
	j, e := s.Store.Job(done.ID)
	if e != nil || j.State != jobs.Done || done.TargetID == 0 {
		return
	}
	base := strings.TrimSpace(j.P("result_msg"))
	if base == "" {
		base = j.LastMsg
		for _, p := range []string{stillPendingPrefix, recheckFailPrefix} {
			if i := strings.Index(base, p); i >= 0 {
				base = strings.TrimSpace(strings.TrimRight(base[:i], ".; "))
			}
		}
		if j.Params == nil {
			j.Params = map[string]string{}
		}
		j.Params["result_msg"] = base
	}
	msg := base
	switch {
	case err != nil:
		msg = join(base, recheckFailPrefix+err.Error())
	case isUpdate(j):
		rs, _ := s.Store.Results()
		tg, te := s.Store.Target(j.TargetID)
		if te == nil {
			if why := stillPendingReason(j, tg, rs[j.TargetID]); why != "" {
				msg = join(base, stillPendingPrefix+why)
			}
		}
	}
	if msg == j.LastMsg {
		return
	}
	j.LastMsg = clipMsg(msg, 300)
	s.Store.SaveJob(j)
}

func join(a, b string) string {
	if a == "" || a == "done" {
		return b
	}
	return a + ". " + b
}

func clipMsg(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func isUpdate(j *jobs.Job) bool {
	return (j.Kind == jobs.KindOS || j.Kind == jobs.KindContainer) && j.Action == "update"
}

// stillPendingReason says why an item is still pending after a successful update, or "" when it is
// gone: the tag is unchanged, the registry digest differs, the container was not recreated, a package
// was held back, or a reboot is needed.
func stillPendingReason(j *jobs.Job, tg *store.Target, r *store.ResultRow) string {
	if r == nil || !r.OK {
		return ""
	}
	if j.Kind == jobs.KindContainer {
		pre := j.Subject + ":"
		for _, n := range r.Notes {
			if strings.HasPrefix(n, pre) && strings.Contains(n, "no longer tagged") {
				return "the container was not recreated, so it still runs the old image"
			}
		}
		for _, p := range r.Pending {
			if !strings.HasPrefix(p, pre) {
				continue
			}
			switch {
			case strings.Contains(p, "newer image behind"):
				return "the registry digest still differs from the image the container runs"
			case strings.Contains(p, "->"):
				return "the tag is unchanged: the compose file still names the old version, so a newer one is still offered"
			}
			return "the registry still reports a newer image"
		}
		return ""
	}
	if tg != nil && tg.Kind == "docker" {
		return "" // a Docker system's pending items are containers, not operating system packages
	}
	if len(r.Pending) == 0 {
		return ""
	}
	for _, n := range r.Notes {
		if strings.Contains(strings.ToLower(n), "reboot") {
			return "a reboot is needed"
		}
	}
	return "a package was held back (see the system for the list)"
}

// kickLive reads live status in the background when the last reading is older than maxAge (never
// shorter than the 15 s minimum). It is what a widget's Refresh option runs.
func (s *Server) kickLive(maxAge time.Duration) {
	if maxAge < runner.MinLiveEvery*time.Second {
		maxAge = runner.MinLiveEvery * time.Second
	}
	if time.Since(s.Runner.LiveLast()) < maxAge {
		return
	}
	go s.Runner.LiveAll(context.Background())
}

// livePages are the pages that draw live figures (state, CPU, memory). They reload on the live-status
// interval, through the one meta refresh tag every page shares (see setRefresh).
var livePages = map[string]bool{"dashboard": true, "systems": true}

// liveRefreshSecs is the live-status interval in whole seconds.
func (s *Server) liveRefreshSecs() int {
	if s.Runner.LiveOff() {
		return 0
	}
	return int(s.Runner.LiveEvery() / time.Second)
}

// osScan is what the last read of a Docker host's packages found. Lighthouse reads them only when the
// system has a stored SSH login; without one the host is simply not checked.
type osScan struct {
	At     time.Time `json:"at"`
	Items  []string  `json:"items,omitempty"`
	Reboot bool      `json:"reboot,omitempty"`
	Err    string    `json:"err,omitempty"`
}

func osScanKey(tid int64) string { return "os_scan:" + strconv.FormatInt(tid, 10) }

// scanDockerOS runs after each system's check. For a Docker host with a stored SSH login it reads the
// pending packages and remembers them.
func (s *Server) scanDockerOS(ctx context.Context, t *store.Target) {
	if t.Kind != "docker" || s.Store.Cred(sched.SSHCredKey(t.ID)) == "" {
		return
	}
	sc := osScan{At: time.Now()}
	p, err := s.Sched.CheckOS(ctx, t)
	if err != nil {
		sc.Err = sched.Plain(err)
	} else {
		sc.Items, sc.Reboot = p.Items, p.Reboot
	}
	if b, err := json.Marshal(sc); err == nil {
		s.Store.SetSetting(osScanKey(t.ID), string(b))
	}
}

// osScanOf is the last read of a Docker host's packages, if there is one.
func (s *Server) osScanOf(tid int64) (osScan, bool) {
	var sc osScan
	raw := s.Store.Setting(osScanKey(tid), "")
	if raw == "" || json.Unmarshal([]byte(raw), &sc) != nil || sc.At.IsZero() {
		return sc, false
	}
	return sc, true
}
