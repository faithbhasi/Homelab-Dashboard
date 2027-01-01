package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/jobs"
	"github.com/faithbhasi/lighthouse/internal/patch"
	"github.com/faithbhasi/lighthouse/internal/store"
	"github.com/faithbhasi/lighthouse/internal/updater"
)

// HealthWait is how long the post-update check waits for a container to be running and healthy.
var HealthWait = 90 * time.Second

// healthPoll is the gap between checks. Tests shorten it.
var healthPoll = 3 * time.Second

// container updates a Docker Compose service: read the compose labels from the read-only Docker API,
// then over SSH run "docker compose pull <service>" and "docker compose up -d <service>". It needs no
// writable Docker socket.
type container struct{ s *Scheduler }

func (c container) target(j *jobs.Job) (*store.Target, error) {
	tg, err := c.s.Store.Target(j.TargetID)
	if err != nil {
		return nil, errors.New("the system is gone")
	}
	if tg.Kind != "docker" {
		return nil, errors.New("container updates run on Docker systems")
	}
	if !tg.Mode().AtLeast(jobs.TrustManual) {
		return nil, fmt.Errorf("updates are off for %s (Notify only). Change its mode first", tg.Name)
	}
	return tg, nil
}

// plan re-reads the container and refuses to go on when it is not what the preview showed.
func (c container) plan(ctx context.Context, j *jobs.Job, tg *store.Target) (*ContainerPlan, error) {
	p, err := c.s.PlanContainer(ctx, tg, j.Subject)
	if err != nil {
		return nil, err
	}
	if p.Manual != "" {
		return nil, fmt.Errorf("%s: update manually: %s", j.Subject, p.Manual)
	}
	if j.Action == "update" && j.P("by") != "schedule" && j.P("commands") != "" && updater.Lines(p.Commands) != j.P("commands") {
		return nil, errors.New("the container changed since the preview, so the commands that were shown are not the ones that would run. Preview it again")
	}
	return p, nil
}

func (c container) Precheck(ctx context.Context, j *jobs.Job, l *jobs.Log) error {
	tg, err := c.target(j)
	if err != nil {
		return err
	}
	p, err := c.plan(ctx, j, tg)
	if err != nil {
		return err
	}
	// the policy: a window (or any run nobody asked for) needs Auto; a person pressing Update now needs it not to be Never
	automatic := j.When.Mode == jobs.ModeWindow || j.P("by") == "schedule"
	switch {
	case p.Policy == jobs.PolicyNever:
		return fmt.Errorf("updates are switched off for %s, so Lighthouse will not update it. Allow updates for it under the system's update settings first", j.Subject)
	case automatic && p.Policy != jobs.PolicyAuto:
		return fmt.Errorf("%s is not set to update by itself. Tick \"Also by itself (automatic updates)\" for it first", j.Subject)
	}
	l.Printf("%s runs image %s (%s).", j.Subject, p.Container.Image, short(p.Container.ImageID))
	for k, v := range p.Params() {
		if k != "commands" {
			j.Set(k, v)
		}
	}
	if j.Guard.DiskCheck {
		if err := c.s.diskCheck(ctx, j, tg, true, l); err != nil {
			return err
		}
	}
	return c.s.guestGuards(ctx, j, tg, l)
}

// verb is the word of a command that says what it does.
func verb(argv []string) string {
	if argv[0] == updater.SelfUp[0] {
		return "restarting Lighthouse (see journalctl -u lighthouse-self on its machine)"
	}
	for _, a := range argv {
		if a == "build" || a == "pull" {
			return a
		}
	}
	return argv[len(argv)-2]
}

func short(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func (c container) Execute(ctx context.Context, j *jobs.Job, l *jobs.Log) error {
	tg, err := c.target(j)
	if err != nil {
		return err
	}
	p, err := c.plan(ctx, j, tg)
	if err != nil {
		return err
	}
	ex, err := c.s.dial(ctx, j, tg)
	if err != nil {
		return err
	}
	defer ex.Close()
	for i, argv := range p.Commands {
		if i == len(p.Commands)-1 {
			if p.Commands[0][0] == "git" {
				j.Set("git", gitBuilt(ctx, ex, p.Compose.WorkingDir))
			}
			if p.Self {
				l.Printf("Now Lighthouse replaces itself. This page comes back by itself, usually within a minute.")
				j.Set("handoff", "1") // the new Lighthouse looks up the result, see Resume
				c.s.Store.SaveJob(j)
				defer delete(j.Params, "handoff")
			}
		}
		l.Printf("$ %s", updater.Shell(argv))
		git := argv[0] == "git"
		out, err := patch.Run(ctx, ex, !git, argv...) // git runs as the user who owns the folder, not as root
		l.Output(out)
		if err != nil {
			if why := gitWhy(p.Compose.WorkingDir, out+" "+err.Error()); git && why != "" {
				return errors.New(why + ". Nothing was changed")
			}
			return fmt.Errorf("%s failed: %w", verb(argv), err)
		}
	}
	return nil
}

// Verify is the post-update health check: the service must be running, and healthy when it reports health.
func (c container) Verify(ctx context.Context, j *jobs.Job, l *jobs.Log) error {
	tg, err := c.target(j)
	if err != nil {
		return err
	}
	if err := c.s.waitHealthy(ctx, tg, j, l); err != nil {
		return err
	}
	c.rememberGit(j, l)
	return nil
}

func (c container) rememberGit(j *jobs.Job, l *jobs.Log) {
	if j.P("git") != "" {
		c.s.Store.SetSetting(gitKey(j.TargetID, j.Subject), j.P("new_image")+" "+j.P("git"))
		l.Printf("From now on a check asks GitHub whether there is newer code.")
	}
}

// Resume ends the update that replaced Lighthouse: this is the new one, so it runs, and only its image is looked up.
func (c container) Resume(ctx context.Context, j *jobs.Job, l *jobs.Log) error {
	tg, err := c.target(j)
	if err != nil {
		return err
	}
	l.Printf("Lighthouse is back.")
	for deadline := time.Now().Add(HealthWait); ; {
		items, err := checks.DockerContainers(ctx, c.s.DockerClient(), tg.Config["url"])
		for _, ct := range items {
			if ct.Name != j.Subject {
				continue
			}
			if ct.ImageID == j.P("prev_image") {
				return errors.New("Lighthouse restarted, but it still runs the version from before. See journalctl -u lighthouse-self on its machine")
			}
			j.Set("new_image", ct.ImageID)
			l.Printf("It runs on image %s now.", short(ct.ImageID))
			c.rememberGit(j, l)
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("Lighthouse restarted during its update, but Docker does not say which version it runs now (%v)", err)
		}
		time.Sleep(healthPoll)
	}
}

func (s *Scheduler) waitHealthy(ctx context.Context, tg *store.Target, j *jobs.Job, l *jobs.Log) error {
	deadline := time.Now().Add(HealthWait)
	var last string
	for {
		items, err := checks.DockerContainers(ctx, s.DockerClient(), tg.Config["url"])
		if err != nil {
			last = "Docker did not answer: " + err.Error()
		} else {
			found := false
			for _, ct := range items {
				if j.P("service") == "" || ct.Labels[updater.LabelService] != j.P("service") || ct.Labels[updater.LabelProject] != j.P("project") {
					continue
				}
				found = true
				last = ct.State + " (" + ct.Status + ")"
				switch {
				case ct.State == "running" && strings.Contains(ct.Status, "(unhealthy)"):
				case ct.State == "running" && strings.Contains(ct.Status, "health: starting"):
				case ct.State == "running":
					if ct.ImageID == j.P("prev_image") && j.Action == "update" {
						l.Printf("%s is running and healthy. Its image did not change: it was already up to date.", j.Subject)
					} else {
						l.Printf("%s is running and healthy on image %s.", j.Subject, short(ct.ImageID))
					}
					j.Set("new_image", ct.ImageID)
					return nil
				case ct.State == "exited" || ct.State == "dead":
					return fmt.Errorf("%s stopped after the update (%s)", j.Subject, ct.Status)
				}
			}
			if !found {
				last = "not found"
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s was not running and healthy %s after the update (last seen: %s)", j.Subject, HealthWait, last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(healthPoll):
		}
	}
}

// Rollback puts the image the container ran before back under its tag, and recreates the service.
func (c container) Rollback(ctx context.Context, j *jobs.Job, l *jobs.Log) error {
	if j.P("self") == "1" {
		return jobs.ErrNoRollback // it would stop half way, and an older version may not read the newer database
	}
	tg, err := c.target(j)
	if err != nil {
		return err
	}
	cp, err := updater.ParseCompose(map[string]string{updater.LabelProject: j.P("project"), updater.LabelService: j.P("service"),
		updater.LabelWorkingDir: j.P("dir"), updater.LabelConfigs: j.P("files")})
	if err != nil {
		return err
	}
	cmds, err := cp.RollbackCommands(j.P("prev_image"), j.P("image"))
	if err != nil {
		return err
	}
	ex, err := c.s.dial(ctx, j, tg)
	if err != nil {
		return err
	}
	defer ex.Close()
	for _, argv := range cmds {
		l.Printf("$ %s", updater.Shell(argv))
		out, err := patch.Run(ctx, ex, true, argv...)
		l.Output(out)
		if err != nil {
			return fmt.Errorf("rollback failed: %w", err)
		}
	}
	return c.s.waitHealthy(ctx, tg, j, l)
}

// diskCheck refuses to start an update on a machine that is nearly out of space.
func (s *Scheduler) diskCheck(ctx context.Context, j *jobs.Job, tg *store.Target, docker bool, l *jobs.Log) error {
	ex, err := s.dial(ctx, j, tg)
	if err != nil {
		return err
	}
	defer ex.Close()
	out, err := patch.Run(ctx, ex, false, updater.DFCommand(docker)...)
	if err != nil && out == "" {
		return fmt.Errorf("could not read the free disk space: %w", err)
	}
	min := j.Guard.MinFreeMB
	if min <= 0 {
		min = jobs.DefaultMinFreeMB
	}
	msg, err := updater.DiskOK(out, min)
	if err != nil {
		return err
	}
	l.Printf("Disk check passed: %s.", msg)
	return nil
}
