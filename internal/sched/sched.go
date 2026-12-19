// Package sched runs the scheduled tasks: a container restart, a guest reboot, at a chosen time of day
// on chosen days. A task can only do what its system's opt-in already allows, and only the few actions
// listed below. A Proxmox power task also needs a credential that is held in memory only.
package sched

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Allowed actions per kind. Force stop is deliberately not schedulable.
var (
	DockerActions = map[string]bool{"restart": true, "start": true, "stop": true}
	GuestActions  = map[string]bool{"start": true, "shutdown": true, "reboot": true}
)

// SettingStoreCred is "1" when the user lets Lighthouse keep the Proxmox token of a task, encrypted.
// The default is off: the token is held in memory only.
const SettingStoreCred = "task_cred_store"

// MaxLate is how far past its time a task may still run. After a longer outage the run is skipped
// instead of firing at a surprising moment.
const MaxLate = 10 * time.Minute

type Scheduler struct {
	Store  *store.Store
	Box    *secrets.Box
	Vault  *secrets.Vault
	Notify func(ctx context.Context, title, body string) error // optional: failures are sent here
	Now    func() time.Time
	// replaceable in tests
	DockerClient func() *http.Client
	PVEClient    func(cfg map[string]string) *http.Client
	Dial         func(ctx context.Context, addr string, hk ssh.PublicKey, c patch.Cred) (patch.Executor, error)
}

func New(st *store.Store, box *secrets.Box, v *secrets.Vault) *Scheduler {
	return &Scheduler{Store: st, Box: box, Vault: v, Now: time.Now,
		DockerClient: func() *http.Client { return checks.HTTPClient(nil, 60*time.Second) },
		PVEClient:    func(cfg map[string]string) *http.Client { return checks.HTTPClient(runner.TLSFor(cfg), 60*time.Second) },
		Dial:         patch.DialSSH}
}

// VaultKey is where a task's Proxmox credential is held.
func VaultKey(id int64) string { return "task:" + strconv.FormatInt(id, 10) }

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

// Run ticks every 20 seconds until ctx ends.
func (s *Scheduler) Run(ctx context.Context) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Tick(ctx)
		}
	}
}

// Tick runs every enabled task that is due.
func (s *Scheduler) Tick(ctx context.Context) {
	now := s.Now()
	tasks, err := s.Store.Tasks()
	if err != nil {
		log.Printf("tasks: %v", err)
		return
	}
	for _, t := range tasks {
		if !t.Enabled || t.Next.IsZero() || t.Next.After(now) {
			continue
		}
		next := NextDue(now, t.Days, t.At)
		if now.Sub(t.Next) > MaxLate {
			s.Store.RecordTaskRun(t.ID, now, false, "skipped: Lighthouse was not running at "+t.Next.Format("15:04")+" and it is too late to run now", next)
			s.Store.Audit("schedule:"+t.Name, "task-skipped", t.Label)
			continue
		}
		msg, err := s.Execute(ctx, t)
		ok := err == nil
		if err != nil {
			msg = err.Error()
			s.Store.Audit("schedule:"+t.Name, "task-failed", t.Label+": "+msg)
			if s.Notify != nil {
				s.Notify(ctx, "Lighthouse: scheduled task failed", t.Name+" ("+t.Label+"): "+msg)
			}
		} else {
			s.Store.Audit("schedule:"+t.Name, "task-"+t.Action, t.Label+": "+msg)
		}
		s.Store.RecordTaskRun(t.ID, now, ok, msg, next)
	}
}

// Execute does one task now and says what happened.
func (s *Scheduler) Execute(ctx context.Context, t *store.Task) (string, error) {
	limit := 2 * time.Minute
	if t.Kind == "script" {
		limit = ScriptTimeout + time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	tg, err := s.Store.Target(t.TargetID)
	if err != nil {
		return "", fmt.Errorf("the system is gone")
	}
	switch t.Kind {
	case "docker":
		return s.docker(ctx, t, tg)
	case "guest":
		return s.guest(ctx, t, tg)
	case "script":
		return s.script(ctx, t, tg)
	}
	return "", fmt.Errorf("unknown task kind")
}

func (s *Scheduler) docker(ctx context.Context, t *store.Task, tg *store.Target) (string, error) {
	if tg.Kind != "docker" || tg.Config["control"] != "1" {
		return "", fmt.Errorf("start, restart and stop is switched off for %s", tg.Name)
	}
	if !DockerActions[t.Action] {
		return "", fmt.Errorf("unknown action")
	}
	cl := s.DockerClient()
	items, err := checks.DockerContainers(ctx, cl, tg.Config["url"])
	if err != nil {
		return "", err
	}
	var ct *checks.Container
	for i := range items {
		if items[i].Name == t.Subject {
			ct = &items[i]
		}
	}
	if ct == nil {
		return "", fmt.Errorf("no container named %s on %s", t.Subject, tg.Name)
	}
	if t.Action != "start" && (checks.IsSelf(*ct) || checks.IsProxy(*ct)) {
		return "", fmt.Errorf("Lighthouse will not %s itself or its Docker socket proxy", t.Action)
	}
	if t.Action == "start" && ct.State == "running" {
		return "already running, nothing to do", nil
	}
	if t.Action == "stop" && ct.State != "running" {
		return "already stopped, nothing to do", nil
	}
	if err := checks.DockerControl(ctx, cl, tg.Config["url"], ct.ID, t.Action); err != nil {
		return "", err
	}
	return "done", nil
}

func (s *Scheduler) guest(ctx context.Context, t *store.Task, tg *store.Target) (string, error) {
	if tg.Kind != "proxmox" || tg.Config["control"] != "1" {
		return "", fmt.Errorf("power actions are switched off for %s", tg.Name)
	}
	if !GuestActions[t.Action] {
		return "", fmt.Errorf("unknown action")
	}
	vmid, _ := strconv.Atoi(t.Subject)
	secret, err := s.Box.Open(tg.SecretSealed, tg.AAD())
	if err != nil {
		return "", err
	}
	cl := s.PVEClient(tg.Config)
	guests, err := checks.ProxmoxGuests(ctx, cl, tg.Config["url"], tg.Config["token_id"], string(secret))
	secrets.Zero(secret)
	if err != nil {
		return "", err
	}
	var g *checks.Guest
	for i := range guests {
		if guests[i].VMID == vmid && guests[i].Node == t.Node && guests[i].Type == t.CType {
			g = &guests[i]
		}
	}
	if g == nil {
		return "", fmt.Errorf("guest %d not found on %s", vmid, tg.Name)
	}
	running := g.Status == "running"
	if t.Action == "start" && running {
		return "already running, nothing to do", nil
	}
	if t.Action != "start" && !running {
		return "already stopped, nothing to do", nil
	}
	use := func(b []byte) error {
		id, sec, _ := strings.Cut(string(b), "\n")
		return checks.ProxmoxControl(ctx, cl, tg.Config["url"], *g, t.Action, id, sec)
	}
	err = s.Vault.With(VaultKey(t.ID), use)
	if errors.Is(err, secrets.ErrNoCredential) && s.Store.Setting(SettingStoreCred, "0") == "1" {
		// the user chose to keep an encrypted copy so tasks survive a restart
		if sealed := s.Store.TaskCred(t.ID); sealed != "" {
			if b, oerr := s.Box.Open(sealed, store.TaskCredAAD(t.ID)); oerr == nil {
				err = use(b)
				secrets.Zero(b)
			}
		}
	}
	if errors.Is(err, secrets.ErrNoCredential) {
		return "", fmt.Errorf("the Proxmox credential for this task has expired or Lighthouse restarted. Arm the task again on the Schedules page")
	}
	if err != nil {
		return "", err
	}
	return "done", nil
}
