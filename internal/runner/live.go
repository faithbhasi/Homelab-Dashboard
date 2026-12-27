package runner

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Two refresh jobs run side by side:
//
//   - the update check (ScanAll, ScanOne): registry digests and package lists, as before;
//   - live status (LiveAll): state, CPU and memory only. It makes no registry lookups, so it is cheap
//     enough to run every minute, and it never touches the pending list.

// Live status interval, in seconds.
const (
	DefaultLiveEvery = 60
	MinLiveEvery     = 15
	MaxLiveEvery     = 3600
)

// LiveEvery is how often live status is read, from the live_every setting (seconds, at least 15).
func (r *Runner) LiveEvery() time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(r.Store.Setting("live_every", "")))
	if err != nil || n <= 0 { // 0 is Off, see LiveOff; the interval is then only a default
		n = DefaultLiveEvery
	}
	if n < MinLiveEvery {
		n = MinLiveEvery
	}
	if n > MaxLiveEvery {
		n = MaxLiveEvery
	}
	return time.Duration(n) * time.Second
}

// LiveOff is true when the person turned the usage refresh off (live_every is 0). Nothing then polls on
// its own; Check now and the update checks still work.
func (r *Runner) LiveOff() bool {
	n, err := strconv.Atoi(strings.TrimSpace(r.Store.Setting("live_every", "")))
	return err == nil && n == 0
}

// liveKinds are the system types that report state and usage between update checks.
var liveKinds = map[string]bool{"docker": true, "proxmox": true}

// LiveLast is when live status was last polled (zero before the first poll).
func (r *Runner) LiveLast() time.Time { r.liveMu.Lock(); defer r.liveMu.Unlock(); return r.liveLast }

// LiveAll reads live status of every system that has any, one after another. It returns false when a
// poll is already running.
func (r *Runner) LiveAll(ctx context.Context) bool {
	r.liveMu.Lock()
	if r.liveBusy {
		r.liveMu.Unlock()
		return false
	}
	r.liveBusy = true
	r.liveMu.Unlock()
	defer func() { r.liveMu.Lock(); r.liveBusy, r.liveLast = false, time.Now(); r.liveMu.Unlock() }()
	ts, err := r.Store.Targets()
	if err != nil {
		return true
	}
	for _, t := range ts {
		if ctx.Err() != nil {
			break
		}
		if liveKinds[t.Kind] {
			r.liveOne(ctx, t)
		}
	}
	return true
}

func (r *Runner) liveOne(ctx context.Context, t *store.Target) {
	var secret []byte
	if t.SecretSealed != "" {
		sec, err := r.Box.Open(t.SecretSealed, t.AAD())
		if err != nil {
			return
		}
		secret = sec
	}
	res := r.safeCheck(checks.WithLive(ctx), t)(secret)
	secrets.Zero(secret)
	r.compare(t, res.Resources, true, res.Err)
	if res.Err != nil {
		return // a failed poll keeps the last good reading; the next update check reports the failure
	}
	if rows, _ := r.Store.Results(); t.Kind == "docker" && rows[t.ID] != nil { // a poll does not read the sizes
		size := map[string]int64{}
		for _, x := range rows[t.ID].Resources {
			size[x.Name] = x.DiskUsed
		}
		for i := range res.Resources {
			res.Resources[i].DiskUsed = size[res.Resources[i].Name]
		}
	}
	if err := r.Store.SaveLive(t.ID, res.Resources, time.Now()); err != nil {
		log.Printf("save live status: %v", err)
	}
	// usage history: one sample per poll, but never more often than the poll itself
	r.Store.AddSamplesEvery(t.ID, time.Now(), res.Resources, r.liveInterval()-time.Second)
}

// ActiveWindow is how long after a person last used the dashboard the live poll keeps running.
const ActiveWindow = 10 * time.Minute

// Touch records that a person is using the dashboard now. It is a lock and a timestamp, so it is free
// to call on every page request.
func (r *Runner) Touch() { r.liveMu.Lock(); r.activeAt = time.Now(); r.liveMu.Unlock() }

// SetActiveFor changes how long a person counts as active (for tests). Zero restores ActiveWindow.
func (r *Runner) SetActiveFor(d time.Duration) { r.liveMu.Lock(); r.activeFor = d; r.liveMu.Unlock() }

// Active reports whether a person used the dashboard within ActiveWindow.
func (r *Runner) Active() bool {
	r.liveMu.Lock()
	defer r.liveMu.Unlock()
	w := ActiveWindow
	if r.activeFor > 0 {
		w = r.activeFor
	}
	return !r.activeAt.IsZero() && time.Since(r.activeAt) <= w
}

// liveWanted is true while the poll is worth its cost: someone looked recently, or an alert rule needs
// fresh state. With nobody looking and no such rule it costs nothing.
func (r *Runner) liveWanted() bool {
	if r.LiveOff() {
		return false
	}
	return r.Active() || (r.LiveWanted != nil && r.LiveWanted())
}

func (r *Runner) liveInterval() time.Duration {
	if r.LiveFixed > 0 {
		return r.LiveFixed
	}
	return r.LiveEvery()
}

// LiveLoop polls live status until ctx ends, on the live_every interval, but only while a person has
// been active in the last ten minutes or an alert rule needs fresh state. The interval is read every
// tick, so a change in settings applies at once. Pages that show live figures reload on the same
// interval (one meta refresh tag), so what a poll finds reaches an open page without a manual reload.
func (r *Runner) LiveLoop(ctx context.Context) {
	every := r.LiveTick
	if every <= 0 {
		every = 5 * time.Second
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if r.liveWanted() && time.Since(r.LiveLast()) >= r.liveInterval() && !r.Running() {
			r.LiveAll(ctx)
		}
	}
}
