package sched

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
	"github.com/faithbhasi/homelab-dashboard/internal/updater"
)

// osUpdate runs an OS package update with the machine-side mechanism the patch page already uses: it
// writes a script into /run and arms a one-shot systemd timer that runs it as root, here with a delay
// of a few seconds. The machine does the work, so the update goes on even if Lighthouse stops. While
// it runs, Lighthouse stays connected and shows the machine's own log.
type osUpdate struct{ s *Scheduler }

// OSTimeout is how long an update may take before it is called failed.
var OSTimeout = 60 * time.Minute

// osPoll is the gap between reads of the machine's log. Tests shorten it.
var osPoll = 4 * time.Second

// osRead is how long one look at the machine may take, and osStart how long its update may take to begin.
var (
	osRead  = time.Minute
	osStart = 3 * time.Minute
)

func (o osUpdate) target(j *jobs.Job) (*store.Target, error) {
	tg, err := o.s.Store.Target(j.TargetID)
	if err != nil {
		return nil, errors.New("the system is gone")
	}
	if tg.Kind != "linux" && tg.Kind != "proxmox" && tg.Kind != "docker" {
		return nil, errors.New("OS updates run on Linux, Proxmox and Docker hosts")
	}
	if !tg.Mode().AtLeast(jobs.TrustManual) {
		return nil, fmt.Errorf("updates are off for %s (Notify only). Change its mode first", tg.Name)
	}
	return tg, nil
}

func (o osUpdate) plan(j *jobs.Job, tg *store.Target) (*OSPlan, error) {
	id := j.P("job_id")
	window := j.When.Mode == jobs.ModeWindow || windowJob(j) // a one-off window has no preview either
	if window {                                              // every run gets its own timer and log on the machine
		b := make([]byte, 4)
		rand.Read(b)
		id = hex.EncodeToString(b)
	}
	if id == "" {
		return nil, errors.New("the job has no hand-off id")
	}
	p, err := PlanOS(tg, patch.Reboot(j.P("reboot")), id)
	if err != nil {
		return nil, err
	}
	if !window && p.Commands != j.P("commands") {
		return nil, errors.New("the commands changed since the preview, so the ones that were shown are not the ones that would run. Preview it again")
	}
	return p, nil
}

func (o osUpdate) Precheck(ctx context.Context, j *jobs.Job, l *jobs.Log) error {
	tg, err := o.target(j)
	if err != nil {
		return err
	}
	p, err := o.plan(j, tg)
	if err != nil {
		return err
	}
	if !p.Helper && !o.s.Vault.Has(JobKey(j.ID)) {
		// without the helper the login is a root shell: it may be used only when a person typed it for this job
		return fmt.Errorf("the stored login of %s may run operating system updates only through the helper script, which is not switched on for it. Install the helper (update settings) or type the login for this update", tg.Name)
	}
	ex, err := o.s.dial(ctx, j, tg)
	if err != nil {
		return err
	}
	defer ex.Close()
	if p.Helper {
		if out, err := patch.Run(ctx, ex, false, "test", "-x", updater.HelperPath); err != nil {
			return fmt.Errorf("the helper %s is not installed on the machine (%s). Install it from the update settings page, or switch the helper off", updater.HelperPath, strings.TrimSpace(out))
		}
		l.Printf("The helper is installed on the machine.")
	} else {
		warns, err := patch.Preflight(ctx, ex, p.Job)
		if err != nil {
			return err
		}
		for _, w := range warns {
			l.Printf("Warning: %s", w)
		}
		l.Printf("The machine can run the update (systemd-run is there).")
	}
	if j.Guard.DiskCheck {
		if out, err := patch.Run(ctx, ex, false, "df", "-Pk", "/", "/var"); err == nil || out != "" {
			min := j.Guard.MinFreeMB
			if min <= 0 {
				min = jobs.DefaultMinFreeMB
			}
			if msg, err := updater.DiskOK(out, min); err != nil {
				return err
			} else {
				l.Printf("Disk check passed: %s.", msg)
			}
		}
	}
	return o.s.guestGuards(ctx, j, tg, l)
}

func (o osUpdate) Execute(ctx context.Context, j *jobs.Job, l *jobs.Log) error {
	tg, err := o.target(j)
	if err != nil {
		return err
	}
	p, err := o.plan(j, tg)
	if err != nil {
		return err
	}
	ex, err := o.s.dial(ctx, j, tg)
	if err != nil {
		return err
	}
	defer ex.Close()
	l.Printf("Arming a one-shot timer on the machine (job %s).", p.Job.ID)
	if p.Helper {
		if out, err := patch.Run(ctx, ex, true, updater.HelperPath, p.Job.ID, "5", string(p.Mode), string(p.Job.Reboot)); err != nil {
			return fmt.Errorf("the helper refused: %w %s", err, strings.TrimSpace(out))
		}
	} else if err := patch.Arm(ctx, ex, p.Job); err != nil {
		return err
	}
	// from here the machine carries on by itself, even if Lighthouse stops
	j.Set("handoff", "1")
	j.Set("run_id", p.Job.ID) // to find its log again after a restart
	j.Set("ends", time.Now().Add(OSTimeout).Format(time.RFC3339))
	o.s.Store.SaveJob(j)
	defer func() {
		delete(j.Params, "handoff")
		delete(j.Params, "ends")
	}()
	return o.follow(ctx, ex, p.Job, p.Helper, l)
}

// Resume looks up the result of an update that was running when Lighthouse stopped. It only reads, as the
// plain user, and needs a saved login: a typed one is gone.
func (o osUpdate) Resume(ctx context.Context, j *jobs.Job, l *jobs.Log) error {
	id := j.P("run_id")
	if id == "" {
		id = j.P("job_id")
	}
	pj := patch.Job{ID: id}
	unknown := func(err error) error {
		return fmt.Errorf("Lighthouse restarted during this update, so its result is not known. The machine went on by itself, see %s there (%w)", pj.LogPath(), err)
	}
	tg, err := o.target(j)
	if err != nil {
		return unknown(err)
	}
	c, err := o.s.Login(j, tg)
	if err != nil {
		return unknown(errors.New("there is no saved login to look with"))
	}
	zero(c)
	ex, err := o.s.dial(ctx, j, tg)
	for i := 0; err != nil && i < osRedials; i++ { // the update may be restarting the machine
		time.Sleep(osPoll)
		ex, err = o.s.dial(ctx, j, tg)
	}
	if err != nil {
		return unknown(err)
	}
	defer ex.Close()
	l.Printf("Lighthouse restarted. The machine went on by itself, and this is its log from the start.")
	return o.follow(ctx, ex, pj, true, l)
}

// osRedials is how often Resume tries again to reach the machine.
const osRedials = 30

func zero(c patch.Cred) {
	secrets.Zero(c.Password)
	secrets.Zero(c.Key)
	secrets.Zero(c.Passphrase)
}

// follow reads the machine's log until the script says it is done, or fails.
func (o osUpdate) follow(ctx context.Context, ex patch.Executor, pj patch.Job, helper bool, l *jobs.Log) error {
	// reads are plain commands that need no root; without the helper they go through the same root shell as before
	tail := func(from int) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, osRead) // a machine that goes silent keeps the connection open for ever
		defer cancel()
		if helper {
			out, err := patch.Run(ctx, ex, false, "tail", "-n", fmt.Sprintf("+%d", from), pj.LogPath())
			if err != nil && out == "" && strings.Contains(err.Error(), "No such file") {
				return "", nil
			}
			return out, err
		}
		return ex.Root(ctx, fmt.Sprintf("tail -n +%d %s 2>/dev/null; true", from, pj.LogPath()))
	}
	active := func() string {
		ctx, cancel := context.WithTimeout(ctx, osRead)
		defer cancel()
		if helper {
			out, _ := patch.Run(ctx, ex, false, "systemctl", "is-active", pj.Unit()+".service")
			return out
		}
		out, _ := ex.Root(ctx, "systemctl is-active "+pj.Unit()+".service; true")
		return out
	}
	began := time.Now()
	deadline := began.Add(OSTimeout)
	next := 1 // the next log line to read
	started := false
	rebooting := false
	for {
		out, err := tail(next)
		if err != nil {
			if rebooting {
				l.Printf("The machine is rebooting, so the connection ended. The update itself finished.")
				return nil
			}
			return fmt.Errorf("lost the connection to the machine, so the result is not known. The update may still be running there, see %s (%w)", pj.LogPath(), err)
		}
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		if strings.TrimSpace(out) != "" {
			started = true
			next += len(lines)
			l.Output(out)
			if strings.Contains(out, "== rebooting") {
				rebooting = true
			}
			if strings.Contains(out, "== done") {
				return nil
			}
		}
		if started || time.Since(began) > osStart {
			// the transient service ends either way; a log without "== done" after that means the script stopped on an error
			if s := strings.TrimSpace(active()); s == "failed" || s == "inactive" || s == "unknown" {
				if again, _ := tail(next); strings.Contains(again, "== done") {
					l.Output(again)
					return nil
				}
				if rebooting {
					l.Printf("The machine is rebooting. The update itself finished.")
					return nil
				}
				if !started {
					return errors.New("the update never started on the machine: its timer did not run")
				}
				return errors.New("the update script stopped before it finished (see the log above). The machine's own log is " + pj.LogPath())
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the update did not finish within %s. It may still be running: see %s on the machine", OSTimeout, pj.LogPath())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(osPoll):
		}
	}
}

func (o osUpdate) Verify(ctx context.Context, j *jobs.Job, l *jobs.Log) error {
	l.Printf("The machine reported the update finished.")
	return nil
}

func (o osUpdate) Rollback(context.Context, *jobs.Job, *jobs.Log) error { return jobs.ErrNoRollback }
