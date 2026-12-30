// Package sched wires the job engine (internal/jobs) to the systems it acts on. It holds the executors
// for each kind of job (container power, guest power, scripts, container and OS updates) and the loop
// that ticks the engine. A job can only do what its system's opt-in already allows. A Proxmox power
// job also needs a credential that is held in memory only, unless the user chose encrypted storage.
package sched

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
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
const MaxLate = jobs.DefaultLength

type Scheduler struct {
	// Engine runs the jobs one at a time.
	Engine *jobs.Engine
	Store  *store.Store
	Box    *secrets.Box
	Vault  *secrets.Vault
	Now    func() time.Time

	foundMu sync.Mutex
	// replaceable in tests
	DockerClient func() *http.Client
	PVEClient    func(cfg map[string]string) *http.Client
	Dial         func(ctx context.Context, addr string, hk ssh.PublicKey, c patch.Cred) (patch.Executor, error)
}

func New(st *store.Store, box *secrets.Box, v *secrets.Vault) *Scheduler {
	s := &Scheduler{Store: st, Box: box, Vault: v, Now: time.Now,
		DockerClient: func() *http.Client { return checks.HTTPClient(nil, 60*time.Second) },
		PVEClient:    func(cfg map[string]string) *http.Client { return checks.HTTPClient(runner.TLSFor(cfg), 60*time.Second) },
		Dial:         patch.DialSSH}
	s.Engine = jobs.NewEngine(st)
	s.Engine.Now = func() time.Time { return s.Now() }
	s.Engine.Hold = s.off
	s.Engine.Register(jobs.KindDocker, power{s})
	s.Engine.Register(jobs.KindGuest, power{s})
	s.Engine.Register(jobs.KindScript, power{s})
	s.Engine.Register(jobs.KindContainer, container{s})
	s.Engine.Register(jobs.KindOS, systemUpdate{osUpdate{s}})
	return s
}

// off holds back an automatic update of a container that was switched off after the job was armed.
func (s *Scheduler) off(ctx context.Context, j *jobs.Job) string {
	if j.Kind != jobs.KindContainer || j.P("by") != "schedule" {
		return ""
	}
	if tg, err := s.Store.Target(j.TargetID); err == nil {
		if p, err := s.PlanContainer(ctx, tg, j.Subject); err == nil && p.Container.Off() {
			return j.Subject + " is off, and an update would start it"
		}
	}
	return ""
}

// VaultKey is where a task's Proxmox credential is held.
func VaultKey(id int64) string { return "task:" + strconv.FormatInt(id, 10) }

// NextDue is the first moment after now that falls on one of the days (bit 0 = Sunday) at hh:mm local time.
func NextDue(now time.Time, days int, hhmm string) time.Time { return jobs.NextDue(now, days, hhmm) }

// Run ticks every 20 seconds until ctx ends.
func (s *Scheduler) Run(ctx context.Context) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	s.SyncAll(ctx)
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Tick(context.WithoutCancel(ctx))     // stopping Lighthouse is not the end of a job: Recover sees it still running
			if time.Since(last) > 30*time.Minute { // container policies and the containers themselves change
				s.SyncAll(ctx)
				last = time.Now()
			}
		}
	}
}

// SyncAll makes the window jobs of every Scheduled system match their windows.
func (s *Scheduler) SyncAll(ctx context.Context) {
	ts, err := s.Store.Targets()
	if err != nil {
		return
	}
	for _, t := range ts {
		if t.Mode() == jobs.TrustScheduled || WindowOf(t).On {
			if err := s.SyncWindow(ctx, t, "schedule"); err != nil {
				s.Store.Audit("schedule", "window-sync-failed", t.Name+": "+err.Error())
			}
		}
	}
}

// Tick starts every armed job that is due (see jobs.Engine.Tick).
func (s *Scheduler) Tick(ctx context.Context) { s.Engine.Tick(ctx) }

// power runs the power and script kinds of job.
type power struct{ s *Scheduler }

func (power) Precheck(context.Context, *jobs.Job, *jobs.Log) error { return nil }
func (power) Verify(context.Context, *jobs.Job, *jobs.Log) error   { return nil }
func (power) Rollback(context.Context, *jobs.Job, *jobs.Log) error { return jobs.ErrNoRollback }

func (p power) Execute(ctx context.Context, j *jobs.Job, l *jobs.Log) error {
	msg, err := p.s.execute(ctx, j, l)
	if err != nil {
		return err
	}
	j.Set("result", msg)
	l.Printf("%s", msg)
	return nil
}

// execute does one power or script job now and says what happened.
func (s *Scheduler) execute(ctx context.Context, j *jobs.Job, l *jobs.Log) (string, error) {
	limit := 2 * time.Minute
	if j.Kind == jobs.KindScript {
		limit = ScriptTimeout + time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	tg, err := s.Store.Target(j.TargetID)
	if err != nil {
		return "", fmt.Errorf("the system is gone")
	}
	switch j.Kind {
	case jobs.KindDocker:
		return s.docker(ctx, j, tg)
	case jobs.KindGuest:
		return s.guest(ctx, j, tg)
	case jobs.KindScript:
		return s.script(ctx, j, tg, l)
	}
	return "", fmt.Errorf("unknown job kind")
}

func (s *Scheduler) docker(ctx context.Context, t *jobs.Job, tg *store.Target) (string, error) {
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
	ssh, err := s.DockerPower(ctx, tg, ct.ID, t.Action, func() (patch.Cred, error) {
		c, err := s.Login(t, tg)
		if err != nil {
			err = fmt.Errorf("the Docker socket proxy is read-only and no update login is saved for %s. Save one under Credentials", tg.Name)
		}
		return c, err
	})
	if err != nil {
		return "", err
	}
	if ssh {
		return "done over SSH", nil
	}
	return "done", nil
}

// DockerPower starts, stops or restarts one container through the socket proxy or, when that is read-only, over
// SSH on the confirmed machine with the login that login returns, which it zeroes. ssh says which way it went.
func (s *Scheduler) DockerPower(ctx context.Context, tg *store.Target, id, action string, login func() (patch.Cred, error)) (ssh bool, err error) {
	err = checks.DockerControl(ctx, s.DockerClient(), tg.Config["url"], id, action)
	if !errors.Is(err, checks.ErrProxyReadOnly) {
		return false, err
	}
	addr, hk, err := SSHEndpoint(tg)
	if err != nil {
		return false, fmt.Errorf("the Docker socket proxy is read-only. Confirm the machine under Credentials, Update login, and Lighthouse does it over SSH. Or set POST=1 on the proxy (see docs/docker-control.md)")
	}
	cred, err := login()
	if err != nil {
		return true, err
	}
	defer func() {
		secrets.Zero(cred.Password)
		secrets.Zero(cred.Key)
		secrets.Zero(cred.Passphrase)
	}()
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ex, err := s.Dial(dctx, addr, hk, cred)
	if err != nil {
		return true, fmt.Errorf("could not sign in to %s: %s", addr, Plain(err))
	}
	defer ex.Close()
	if _, err := patch.Run(ctx, ex, true, "docker", action, id); err != nil {
		return true, errors.New(Plain(err))
	}
	return true, nil
}

func (s *Scheduler) guest(ctx context.Context, t *jobs.Job, tg *store.Target) (string, error) {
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
	if errors.Is(err, secrets.ErrNoCredential) {
		// a copy is there only when the person ticked "Save this login"
		if sealed := s.Store.TaskCred(t.ID); sealed != "" {
			if b, oerr := s.Box.Open(sealed, store.TaskCredAAD(t.ID)); oerr == nil {
				err = use(b)
				secrets.Zero(b)
			}
		}
	}
	if errors.Is(err, secrets.ErrNoCredential) {
		return "", fmt.Errorf("the Proxmox credential for this task has expired or Lighthouse restarted. Arm the task again under Automation, Armed & schedules")
	}
	if err != nil {
		return "", err
	}
	return "done", nil
}
