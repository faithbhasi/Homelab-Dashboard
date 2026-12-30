package runner

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/notify"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

var ErrBusy = errors.New("a scan is already running")

// Runner runs scans. Send delivers an alert; it is replaced in tests.
type Runner struct {
	Store *store.Store
	Box   *secrets.Box
	Send  func(ctx context.Context, title, body string) error
	Check func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result
	// After, when set, is called once for each system after a good check, with what it found. It must never
	// fail the scan.
	// More runs after a good check, before its result is saved, and may add to it.
	More  func(ctx context.Context, t *store.Target, res *checks.Result)
	After func(ctx context.Context, t *store.Target, res checks.Result)

	mu      sync.Mutex
	running bool
	queued  int // baseline scans waiting for the running one to finish
	Last    time.Time

	stateMu sync.Mutex
	states  map[int64]*compared // what ran at the last reading, see compare

	liveMu   sync.Mutex
	liveBusy bool
	liveLast time.Time
	activeAt time.Time // when a person last used the dashboard (see Touch)

	// LiveWanted lets an alert rule that needs fresh state keep the live poll running while nobody is
	// looking. Nil means no rule does.
	LiveWanted func() bool
	// LiveTick and LiveFixed are for tests: how often the loop looks, a fixed polling interval that
	// ignores the 15 second minimum. Set them before LiveLoop starts.
	LiveTick, LiveFixed time.Duration
	activeFor           time.Duration

	// Now and Poll are for tests: the clock, and how often the schedule looks at it.
	Now  func() time.Time
	Poll time.Duration
}

func New(s *store.Store, b *secrets.Box) *Runner {
	r := &Runner{Store: s, Box: b, Check: RunCheck}
	r.Send = r.sendToChannels
	r.LiveWanted = r.wantsState
	return r
}

func (r *Runner) sendToChannels(ctx context.Context, title, body string) error {
	chans, err := r.Store.Channels()
	if err != nil {
		return err
	}
	var errs []string
	for _, c := range chans {
		u, err := r.Box.Open(c.URLSealed, c.AAD())
		if err != nil {
			errs = append(errs, c.Name+": "+err.Error())
			continue
		}
		if err := notify.Send(ctx, string(u), title, body); err != nil {
			errs = append(errs, c.Name+": "+err.Error())
		}
		secrets.Zero(u)
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// Summary is what one scan found.
type Summary struct {
	Checked, Failed, Pending int
	NewItems                 int
	Alerted                  bool
}

// ScanAll checks every system one after another (gentle on registries and RAM).
func (r *Runner) ScanAll(ctx context.Context, actor string) (Summary, error) {
	targets, err := r.Store.Targets()
	if err != nil {
		return Summary{}, err
	}
	return r.scan(ctx, actor, targets)
}

// ScanOne is the per-system refresh button. It never sends the digest for the
// other systems, but a new update on this one is still alerted.
func (r *Runner) ScanOne(ctx context.Context, actor string, id int64) (Summary, error) {
	t, err := r.Store.Target(id)
	if err != nil {
		return Summary{}, err
	}
	return r.scan(ctx, actor, []*store.Target{t})
}

// StartScanAll claims the scan right now and runs it in the background, so the caller can rely on
// Running() being true when it returns. It reports false when a scan is already running.
func (r *Runner) StartScanAll(actor string) bool {
	if !r.claim() {
		r.skipped(actor, nil)
		return false
	}
	go func() {
		targets, _ := r.Store.Targets()
		r.scanClaimed(context.Background(), actor, targets)
	}()
	return true
}

// StartScanOne is StartScanAll for one system.
func (r *Runner) StartScanOne(actor string, id int64) bool {
	t, err := r.Store.Target(id)
	if err != nil {
		return false
	}
	if !r.claim() {
		r.skipped(actor, t)
		return false
	}
	go r.scanClaimed(context.Background(), actor, []*store.Target{t})
	return true
}

// skipped records a check somebody asked for while another one was running.
func (r *Runner) skipped(actor string, t *store.Target) {
	c := store.CheckRun{State: "skipped"}
	if t != nil {
		c.Systems = []store.CheckSys{{Name: t.Name, State: "skipped"}}
	}
	r.Store.AuditCheck(actor, "another check was running", c)
}

// openCheck holds who started the check that is running, so one that Lighthouse did not live to finish is recorded.
const openCheck = "check_open"

// Recover records a check that was cut off when Lighthouse stopped. Call it once, at the start.
func (r *Runner) Recover() {
	if who := r.Store.Setting(openCheck, ""); who != "" {
		r.Store.AuditCheck(who, "Lighthouse stopped before it finished", store.CheckRun{State: "stopped"})
		r.Store.SetSetting(openCheck, "")
	}
}

func (r *Runner) claim() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running {
		return false
	}
	r.running = true
	return true
}

func (r *Runner) scan(ctx context.Context, actor string, targets []*store.Target) (Summary, error) {
	if !r.claim() {
		return Summary{}, ErrBusy
	}
	return r.scanClaimed(ctx, actor, targets)
}

func (r *Runner) scanClaimed(ctx context.Context, actor string, targets []*store.Target) (Summary, error) {
	defer func() { r.mu.Lock(); r.running = false; r.Last = time.Now(); r.mu.Unlock() }()

	r.Store.SetSetting(openCheck, orUnknown(actor))
	defer r.Store.SetSetting(openCheck, "")
	started := time.Now()
	var run store.CheckRun
	var sum Summary
	var items []notify.Item
	fresh := map[int64][]string{} // new items per system, to be forgotten again if the alert cannot be delivered
	retryFail := r.unalertedFailures()
	scanned := map[int64]bool{}
	prev, _ := r.Store.Results()
	today := time.Now().Format("2006-01-02")
	weekly := r.Store.Setting("alert_mode", "daily") == "weekly"

	for _, t := range targets {
		if ctx.Err() != nil {
			run.State = "stopped"
			run.Systems = append(run.Systems, store.CheckSys{Name: t.Name, State: "skipped"})
			continue
		}
		scanned[t.ID] = true
		var secret []byte
		if t.SecretSealed != "" {
			sec, err := r.Box.Open(t.SecretSealed, t.AAD())
			if err != nil {
				r.record(t, checks.Result{Checked: time.Now(), Err: err}, prev, &items, &sum, today, weekly, fresh, retryFail)
				run.Systems = append(run.Systems, store.CheckSys{Name: t.Name, Err: err.Error()})
				continue
			}
			secret = sec
		}
		res := r.safeCheck(ctx, t)(secret)
		secrets.Zero(secret)
		if r.More != nil && res.Err == nil {
			r.More(ctx, t, &res)
		}
		before := sum.Pending
		r.record(t, res, prev, &items, &sum, today, weekly, fresh, retryFail)
		cs := store.CheckSys{Name: t.Name, Found: sum.Pending - before}
		if res.Err != nil {
			cs.Err = jobs.Redact(res.Err.Error())
			if len(cs.Err) > 300 {
				cs.Err = strings.ToValidUTF8(cs.Err[:300], "") + "…"
			}
		}
		run.Systems = append(run.Systems, cs)
		if r.After != nil && res.Err == nil {
			r.After(ctx, t, res)
		}
	}

	var title, body string
	var weeklySent bool
	if weekly {
		// weekly mode: on the chosen weekday send everything still pending, once
		if r.weeklyDue() && AlertOn(r.Store, "updates") {
			title, body = notify.Digest(r.allPending(), true)
			weeklySent = title != ""
		} else {
			// failures are still worth telling about the day they happen
			var fails []notify.Item
			for _, it := range items {
				if it.Failed != "" {
					fails = append(fails, it)
				}
			}
			title, body = notify.Digest(fails, false)
		}
	} else {
		title, body = notify.Digest(items, false)
	}
	if title != "" {
		if err := r.Send(ctx, title, body); err != nil {
			log.Printf("alert delivery failed: %v", err)
			r.Store.Audit("system", "alert-failed", err.Error())
			// nothing was delivered, so nothing may count as announced: the next scan tries again
			for id, its := range fresh {
				r.Store.Unsee(id, its)
			}
			var failed []int64
			for _, it := range items {
				if it.Failed != "" {
					failed = append(failed, it.ID)
				}
			}
			r.setUnalerted(scanned, failed)
		} else {
			sum.Alerted = true
			if weeklySent {
				r.Store.SetSetting("last_weekly", time.Now().Format("2006-01-02"))
			}
			r.setUnalerted(scanned, nil)
		}
	} else {
		r.setUnalerted(scanned, nil)
	}
	if len(targets) > 0 {
		run.Ms, run.New = time.Since(started).Milliseconds(), sum.NewItems
		r.Store.AuditCheck(actor, fmt.Sprintf("%d checked, %d failed, %d pending, %d new", sum.Checked, sum.Failed, sum.Pending, sum.NewItems), run)
	}
	return sum, nil
}

func orUnknown(actor string) string {
	if actor == "" {
		return "system"
	}
	return actor
}

func (r *Runner) record(t *store.Target, res checks.Result, prev map[int64]*store.ResultRow, items *[]notify.Item, sum *Summary, today string, weekly bool, fresh map[int64][]string, retryFail map[int64]bool) {
	sum.Checked++
	// The silent baseline is the first *successful* check. A first check that failed (wrong password,
	// host down) must not turn the first good one into a flood of "new" updates.
	baseline := !r.Store.EverOK(t.ID)
	r.compare(t, res.Resources, false, res.Err)
	if err := r.Store.SaveResult(t.ID, res); err != nil {
		log.Printf("save result: %v", err)
	}
	res.Pending = checks.Applying(res.Pending, res.Resources)
	r.Store.AddHistory(today, t.ID, res)
	if res.Err == nil {
		r.Store.AddSamples(t.ID, time.Now(), res.Resources)
	}
	p, hadPrev := prev[t.ID]
	if res.Err != nil {
		sum.Failed++
		// alert when a check starts failing, not on every nightly repeat
		if (!hadPrev || p.OK || retryFail[t.ID]) && AlertOn(r.Store, "checkfail") {
			*items = append(*items, notify.Item{ID: t.ID, System: t.Name, Kind: t.Kind, Failed: res.Err.Error(), Link: r.Link(t.ID, t.Kind, nil, true)})
		}
		return
	}
	all := append([]string(nil), res.Pending...)
	if res.Available != "" {
		all = append(all, "new version "+res.Available)
	}
	sum.Pending += len(all)
	fresh2, err := r.Store.NewItems(t.ID, all, !res.Partial)
	if err != nil {
		log.Printf("seen: %v", err)
		return
	}
	if baseline { // first good scan of a new system: record the baseline, do not flood
		return
	}
	sum.NewItems += len(fresh2)
	if len(fresh2) > 0 && AlertOn(r.Store, "updates") {
		fresh[t.ID] = fresh2
		*items = append(*items, notify.Item{ID: t.ID, System: t.Name, Kind: t.Kind, Lines: fresh2, Link: r.Link(t.ID, t.Kind, fresh2, false)})
	}
}

func (r *Runner) weeklyDue() bool {
	day := r.Store.Setting("weekly_day", "Monday")
	now := time.Now()
	return now.Weekday().String() == day && r.Store.Setting("last_weekly", "") != now.Format("2006-01-02")
}

func (r *Runner) allPending() []notify.Item {
	targets, _ := r.Store.Targets()
	res, _ := r.Store.Results()
	var out []notify.Item
	for _, t := range targets {
		if rr := res[t.ID]; rr != nil && rr.OK {
			lines := append([]string(nil), rr.Pending...)
			if rr.Available != "" {
				lines = append(lines, "new version "+rr.Available)
			}
			if len(lines) > 0 {
				out = append(out, notify.Item{ID: t.ID, System: t.Name, Kind: t.Kind, Lines: lines, Link: r.Link(t.ID, t.Kind, lines, false)})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].System < out[j].System })
	return out
}

// Link is the address an alert carries so one tap opens the right page: the update dialog with exactly what the
// alert is about already ticked (the host, or the containers named in its lines), or the system for a failed
// check. It is empty when the external URL setting is empty, because a relative link means nothing in a push.
func (r *Runner) Link(id int64, kind string, lines []string, failed bool) string {
	ext := strings.TrimRight(strings.TrimSpace(r.Store.Setting("external_url", "")), "/")
	if ext == "" {
		return ""
	}
	sid := strconv.FormatInt(id, 10)
	if failed {
		return ext + "/systems"
	}
	q := url.Values{}
	if kind == "docker" {
		seen := map[string]bool{}
		for _, l := range lines {
			if i := strings.Index(l, ": "); i > 0 && !strings.ContainsAny(l[:i], " \t") && !seen[l[:i]] && len(seen) < 12 {
				seen[l[:i]] = true
				q.Add("sel", sid+":c:"+l[:i])
			}
		}
		if len(seen) > 0 && len(checks.Packages(lines)) > 0 {
			q.Add("sel", sid)
		}
	}
	if len(q["sel"]) == 0 {
		q.Add("sel", sid)
	}
	return ext + "/updates/start?" + q.Encode()
}

// NextRun returns the next occurrence of hh:mm after now, in now's location.
func NextRun(now time.Time, hhmm string) time.Time {
	var h, m int
	if _, err := fmt.Sscanf(hhmm, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		h, m = 0, 0
	}
	n := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if !n.After(now) {
		n = n.AddDate(0, 0, 1)
	}
	return n
}

// NextCheck is when a system that was last checked at that time is checked next: after its own interval, or at the
// nightly time. One that is due is checked within a minute.
func (r *Runner) NextCheck(t *store.Target, checked, now time.Time) time.Time {
	every := r.Every(t)
	if every == 0 {
		return NextRun(now, r.Store.Setting("scan_time", "00:00"))
	}
	if at := checked.Add(every); at.After(now) {
		return at
	}
	return now
}

// NextScan is when any system is checked next.
func (r *Runner) NextScan(now time.Time) time.Time {
	ts, _ := r.Store.Targets()
	res, _ := r.Store.Results()
	var first time.Time
	for _, t := range ts {
		var checked time.Time
		if rr := res[t.ID]; rr != nil {
			checked = rr.Checked
		}
		if at := r.NextCheck(t, checked, now); first.IsZero() || at.Before(first) {
			first = at
		}
	}
	if first.IsZero() {
		return NextRun(now, r.Store.Setting("scan_time", "00:00"))
	}
	return first
}

// Schedule runs the nightly scan until ctx ends. The time is read every minute, so a change in
// settings applies at once instead of after the next scan.
func (r *Runner) Schedule(ctx context.Context) {
	now := r.Now
	if now == nil {
		now = time.Now
	}
	poll := r.Poll
	if poll <= 0 {
		poll = time.Minute
	}
	at := r.Store.Setting("scan_time", "00:00")
	next := NextRun(now(), at)
	for {
		wait := next.Sub(now())
		if wait > poll {
			wait = poll
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		r.scanIntervals(ctx, now())
		if cur := r.Store.Setting("scan_time", "00:00"); cur != at {
			at, next = cur, NextRun(now(), cur) // settings changed: aim at the new time
			continue
		}
		if now().Before(next) {
			continue
		}
		if ts, err := r.Store.Targets(); err == nil {
			var daily []*store.Target
			for _, t := range ts {
				if r.Every(t) == 0 { // systems on their own interval are not part of the nightly run
					daily = append(daily, t)
				}
			}
			if _, err := r.scan(ctx, "schedule", daily); errors.Is(err, ErrBusy) {
				// an interval scan was running at that moment: try again at the next tick instead of skipping the night
				continue
			} else if err != nil {
				log.Printf("scheduled scan: %v", err)
			}
		}
		at = r.Store.Setting("scan_time", "00:00")
		next = NextRun(now(), at)
	}
}

// Every is how often one system is refreshed: its own setting if it has one, else the overview-wide
// setting. Zero means once a day at the nightly check time.
func (r *Runner) Every(t *store.Target) time.Duration {
	return EveryFor(t, r.Store.Setting("scan_every", "0"))
}

// MinEvery and MaxEvery bound a refresh interval, in minutes.
const (
	MinEvery = 5
	MaxEvery = 7 * 24 * 60
)

// EveryFor reads a system's own "poll_every" (minutes) and falls back to the global value.
func EveryFor(t *store.Target, global string) time.Duration {
	for _, v := range []string{t.Config["poll_every"], global} {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= MinEvery && n <= MaxEvery {
			return time.Duration(n) * time.Minute
		}
	}
	return 0
}

// scanIntervals checks the systems that are on an interval and have not been checked for that long.
func (r *Runner) scanIntervals(ctx context.Context, now time.Time) {
	ts, err := r.Store.Targets()
	if err != nil {
		return
	}
	res, _ := r.Store.Results()
	var due []*store.Target
	for _, t := range ts {
		every := r.Every(t)
		if every == 0 {
			continue
		}
		if rr := res[t.ID]; rr == nil || now.Sub(rr.Checked) >= every {
			due = append(due, t)
		}
	}
	if len(due) == 0 || r.Running() {
		return
	}
	if _, err := r.scan(ctx, "schedule", due); err != nil && !errors.Is(err, ErrBusy) {
		log.Printf("interval scan: %v", err)
	}
}

func (r *Runner) Running() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.running || r.queued > 0 }

// QueueScanOne scans one system as soon as no other scan is running. It never drops the request:
// a new system's baseline must be recorded even when another scan is in progress. Running() is true
// from the moment this returns until the scan has finished.
func (r *Runner) QueueScanOne(actor string, id int64) {
	t, err := r.Store.Target(id)
	if err != nil {
		return
	}
	r.mu.Lock()
	r.queued++
	r.mu.Unlock()
	go func() {
		for {
			r.mu.Lock()
			if !r.running {
				r.running = true
				r.queued--
				r.mu.Unlock()
				break
			}
			r.mu.Unlock()
			time.Sleep(25 * time.Millisecond)
		}
		// While this waited, the system may have been deleted and its id handed to a new one. Scan only what was
		// queued: a stale copy would write its result onto the new system.
		if cur, err := r.Store.Target(id); err != nil || cur.Name != t.Name || cur.Kind != t.Kind || !cur.Created.Equal(t.Created) {
			r.mu.Lock()
			r.running = false
			r.mu.Unlock()
			return
		}
		r.scanClaimed(context.Background(), actor, []*store.Target{t})
	}()
}

// safeCheck runs one check and turns a panic inside it into a failed result, so one odd
// response from one system cannot take the whole dashboard down.
func (r *Runner) safeCheck(ctx context.Context, t *store.Target) func(secret []byte) (res checks.Result) {
	return func(secret []byte) (res checks.Result) {
		defer func() {
			if p := recover(); p != nil {
				log.Printf("check of %q panicked: %v", t.Name, p)
				res = checks.Result{Checked: time.Now(), Err: fmt.Errorf("internal error while checking (see the log): %v", p)}
			}
		}()
		return r.Check(ctx, t.Kind, t.Config, secret)
	}
}

const unalertedKey = "unalerted_failures"

// unalertedFailures are systems whose "check failed" alert could not be delivered.
func (r *Runner) unalertedFailures() map[int64]bool {
	m := map[int64]bool{}
	for _, f := range strings.Split(r.Store.Setting(unalertedKey, ""), ",") {
		if id, err := strconv.ParseInt(f, 10, 64); err == nil {
			m[id] = true
		}
	}
	return m
}

// setUnalerted records which failure alerts still need to be delivered. Systems that were not
// part of this scan keep their earlier state.
func (r *Runner) setUnalerted(scanned map[int64]bool, failed []int64) {
	keep := map[int64]bool{}
	for id := range r.unalertedFailures() {
		if !scanned[id] {
			keep[id] = true
		}
	}
	for _, id := range failed {
		keep[id] = true
	}
	var ids []string
	for id := range keep {
		ids = append(ids, strconv.FormatInt(id, 10))
	}
	sort.Strings(ids)
	r.Store.SetSetting(unalertedKey, strings.Join(ids, ","))
}

// LastScan is when the last check finished (zero before the first one).
func (r *Runner) LastScan() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.Last }

// UndeliveredAlerts counts systems whose "check failed" alert could not be sent and will be tried again.
func (r *Runner) UndeliveredAlerts() int { return len(r.unalertedFailures()) }
