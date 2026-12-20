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
	if err != nil || n <= 0 {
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
	if res.Err != nil {
		return // a failed poll keeps the last good reading; the next update check reports the failure
	}
	if err := r.Store.SaveLive(t.ID, res.Resources, time.Now()); err != nil {
		log.Printf("save live status: %v", err)
	}
}

// LiveLoop polls live status until ctx ends. The interval is read every tick, so a change in settings
// applies at once.
func (r *Runner) LiveLoop(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if time.Since(r.LiveLast()) >= r.LiveEvery() && !r.Running() {
			r.LiveAll(ctx)
		}
	}
}
