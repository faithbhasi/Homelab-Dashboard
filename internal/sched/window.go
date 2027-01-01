package sched

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/jobs"
	"github.com/faithbhasi/lighthouse/internal/store"
)

// A maintenance window is stored on the system (Config keys below) and turned into armed jobs by
// SyncWindow: one OS update job, and one container update job for every container whose policy is
// Auto. Only a system in Scheduled mode has any. A recurring window repeats; a one-off runs once.

// Window is the maintenance window of one system.
type Window struct {
	On          bool
	Found       bool      // no time at all: install an update as soon as a check finds it (see ArmFound)
	All         bool      // every container counts as Auto, except databases, DNS servers and the ones a person set (see store.ContainerPolicy)
	Once        bool      // a one-off at At instead of a weekly window
	At          time.Time // one-off start, server time zone
	Days        int       // bit 0 = Sunday ... bit 6 = Saturday
	Start       string    // HH:MM
	Late        int       // minutes a run may start late before it is skipped (default 10)
	OS          bool      // update operating system packages
	Containers  bool      // update Auto containers
	BackupHours int       // require a Proxmox backup newer than this (0 = off)
	Snapshot    bool      // take a Proxmox snapshot first
}

// WindowOf reads a system's window.
func WindowOf(tg *store.Target) Window {
	c := tg.Config
	w := Window{On: c["win_on"] == "1", Found: c["win_found"] == "1", All: c["win_all"] == "1", Once: c["win_once"] != "", Start: c["win_start"], OS: c["win_os"] == "1", Containers: c["win_ctr"] == "1", Snapshot: c["win_snap"] == "1"}
	w.Days, _ = strconv.Atoi(c["win_days"])
	w.Late, _ = strconv.Atoi(c["win_late"])
	w.BackupHours, _ = strconv.Atoi(c["win_backup"])
	if w.Late <= 0 {
		w.Late = int(jobs.DefaultLength / time.Minute)
	}
	if c["win_once"] != "" {
		w.At, _ = time.ParseInLocation("2006-01-02T15:04", c["win_once"], time.Local)
	}
	return w
}

// Config writes the window into a system's config map.
func (w Window) Config(cfg map[string]string) {
	b := func(v bool) string {
		if v {
			return "1"
		}
		return ""
	}
	cfg["win_on"], cfg["win_os"], cfg["win_ctr"], cfg["win_snap"] = b(w.On), b(w.OS), b(w.Containers), b(w.Snapshot)
	cfg["win_found"], cfg["win_all"] = b(w.Found), b(w.All)
	cfg["win_days"], cfg["win_start"] = strconv.Itoa(w.Days), w.Start
	cfg["win_late"], cfg["win_backup"] = strconv.Itoa(w.Late), strconv.Itoa(w.BackupHours)
	cfg["win_once"] = ""
	if w.Once {
		cfg["win_once"] = w.At.Format("2006-01-02T15:04")
	}
	for k, v := range cfg {
		if v == "" && len(k) > 4 && k[:4] == "win_" {
			delete(cfg, k)
		}
	}
}

func (w Window) when() jobs.When {
	if w.Once {
		return jobs.When{Mode: jobs.ModeAt, At: w.At}
	}
	return jobs.When{Mode: jobs.ModeWindow, Days: w.Days, Start: w.Start, Length: time.Duration(w.Late) * time.Minute}
}

func (w Window) guard() jobs.Guardrails {
	return jobs.Guardrails{DiskCheck: true, HealthCheck: true, AutoRollback: true, BackupHours: w.BackupHours, Snapshot: w.Snapshot}
}

// Validate checks a window before it is saved.
func (w Window) Validate(now time.Time) error {
	if !w.On {
		return nil
	}
	if !w.OS && !w.Containers {
		return fmt.Errorf("pick what the window updates: operating system packages, containers, or both")
	}
	if w.Found {
		return nil
	}
	if w.Late < 1 || w.Late > 180 {
		return fmt.Errorf("a run may start late by 1 to 180 minutes")
	}
	if w.Once && !w.At.After(now) {
		return fmt.Errorf("choose a time in the future")
	}
	return w.when().Validate()
}

func windowJob(j *jobs.Job) bool { return j.P("window") == "1" }

// SyncWindow makes the armed jobs of a system match its window and its container policies. It is safe
// to call at any time and does nothing for a system that is not in Scheduled mode (it removes the jobs).
func (s *Scheduler) SyncWindow(ctx context.Context, tg *store.Target, actor string) error {
	w := WindowOf(tg)
	want := map[string]*jobs.Job{}
	if tg.Mode() == jobs.TrustScheduled && w.On && !w.Found {
		if w.OS && (tg.Kind == "linux" || tg.Kind == "proxmox" || tg.Kind == "docker" || tg.Kind == "homeassistant") {
			mode := "update"
			if tg.Kind == "proxmox" {
				mode = "proxmox" // it runs after its guests
			}
			want["os"] = &jobs.Job{Name: "Scheduled OS update on " + tg.Name, Kind: jobs.KindOS, Action: "update", Subject: tg.Name,
				Label: "Scheduled OS update of " + tg.Name, Params: map[string]string{"by": "schedule", "reboot": "never", "mode": mode, "target_name": tg.Name, "self": s.Own(ctx, tg)}}
		}
		if w.Containers && tg.Kind == "docker" {
			items, err := checks.DockerContainers(ctx, s.DockerClient(), tg.Config["url"])
			if err != nil {
				return fmt.Errorf("could not list the containers of %s: %w", tg.Name, err)
			}
			for _, c := range items {
				if c.Off() || s.Store.ContainerPolicy(tg.ID, c.Name, c.Image) != jobs.PolicyAuto {
					continue
				}
				if p, err := s.PlanContainer(ctx, tg, c.Name); err != nil || p.Manual != "" || p.Policy != jobs.PolicyAuto {
					continue
				}
				want["c:"+c.Name] = &jobs.Job{Name: "Scheduled update of " + c.Name, Kind: jobs.KindContainer, Action: "update", Subject: c.Name,
					Label: "Scheduled update of container " + c.Name + " on " + tg.Name, Params: map[string]string{"by": "schedule"}}
			}
		}
	}
	have, _ := s.Store.ActiveJobs()
	seen := map[string]bool{}
	for _, j := range have {
		if j.TargetID == tg.ID && j.P("found") == "1" && j.State == jobs.Armed {
			if !w.foundOn(tg) || j.Kind == jobs.KindContainer && s.Store.ContainerPolicy(tg.ID, j.Subject, j.P("image")) != jobs.PolicyAuto {
				s.Engine.Cancel(j, actor, "Automatic updates were switched off for it.")
			}
			continue
		}
		if j.TargetID != tg.ID || !windowJob(j) || j.State != jobs.Armed {
			continue
		}
		key := "os"
		if j.Kind == jobs.KindContainer {
			key = "c:" + j.Subject
		}
		d, ok := want[key]
		if !ok || seen[key] {
			s.Engine.Cancel(j, actor, "The maintenance window or the container policy changed.")
			continue
		}
		seen[key] = true
		if _, err := s.Engine.Change(j.ID, func(j *jobs.Job) error {
			if j.State != jobs.Armed {
				return jobs.ErrChanged
			}
			was, at := j.When, w.when()
			due := !j.Next.IsZero() && !j.Next.After(s.now()) && was.At.Equal(at.At)
			was.At = at.At
			if !due || was != at { // a run that is due now is the engine's to start or to skip
				j.Next = at.Next(s.now())
			}
			j.When, j.Guard, j.Trust = at, w.guard(), jobs.TrustScheduled
			maps.Copy(j.Params, d.Params)
			return nil
		}); err != nil && !errors.Is(err, jobs.ErrChanged) {
			return err
		}
	}
	if w.Once && !w.At.After(s.now()) {
		return nil // its one time has passed
	}
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if seen[k] {
			continue
		}
		j := want[k]
		j.TargetID, j.Trust, j.When, j.Guard, j.State = tg.ID, jobs.TrustScheduled, w.when(), w.guard(), jobs.Preview
		j.Params["window"] = "1"
		if j.Kind == jobs.KindOS {
			j.Params["job_id"] = "pending"
		}
		if err := s.Store.SaveJob(j); err != nil {
			return err
		}
		if err := s.Engine.Arm(j, actor); err != nil {
			s.Store.DeleteJob(j.ID)
			return err
		}
	}
	return nil
}
