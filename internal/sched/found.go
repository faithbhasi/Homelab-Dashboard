package sched

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// foundWait is how long a found update may wait for other jobs to finish before it is skipped.
const foundWait = 6 * time.Hour

// tried is what ArmFound remembers about the last automatic try of one thing, so an update that failed
// (or that stays on the list after it was installed) is not run again and again.
type tried struct {
	Job   int64    `json:"job"`
	Items []string `json:"items"`
}

// ArmFound is called after each good check with what waits on a system. On a system set to "as soon as one
// is found" it arms a job for each new update; the engine then runs them one at a time.
func (s *Scheduler) ArmFound(ctx context.Context, tid int64, pending []string, partial bool) error {
	s.foundMu.Lock() // two checks at once must not start one update twice
	defer s.foundMu.Unlock()
	tg, err := s.Store.Target(tid) // read again: the check may have started before the settings changed
	if err != nil {
		return err
	}
	w := WindowOf(tg)
	if !w.foundOn(tg) {
		return nil
	}
	wait := map[string][]string{} // "os" or "c:<container>": the lines of the check
	for _, p := range pending {
		if tg.Kind != "docker" {
			wait["os"] = append(wait["os"], p)
		} else if name, what, ok := strings.Cut(p, ": "); ok && strings.HasPrefix(what, "newer image behind") && !strings.Contains(what, "(manual only") {
			wait["c:"+name] = append(wait["c:"+name], p) // a newer fixed tag needs an edited compose file, so a pull would change nothing
		}
	}
	key := "auto_tried:" + strconv.FormatInt(tid, 10)
	done := map[string]tried{}
	json.Unmarshal([]byte(s.Store.Setting(key, "")), &done)
	if !partial {
		for k, d := range done {
			if d.Items = slices.DeleteFunc(d.Items, func(i string) bool { return !slices.Contains(wait[k], i) }); len(d.Items) == 0 {
				delete(done, k)
			} else {
				done[k] = d
			}
		}
	}
	save := func() error {
		b, _ := json.Marshal(done)
		return s.Store.SetSetting(key, string(b))
	}
	active, err := s.Store.ActiveJobs()
	if err != nil {
		return err
	}
	var js []*jobs.Job
	for k, items := range wait {
		name, isCtr := strings.CutPrefix(k, "c:")
		if slices.ContainsFunc(active, func(j *jobs.Job) bool {
			return j.TargetID == tid && !j.When.Recurring() && (isCtr && j.Kind == jobs.KindContainer && j.Subject == name || !isCtr && j.Kind == jobs.KindOS)
		}) {
			continue
		}
		if d, ok := done[k]; ok && !slices.ContainsFunc(items, func(i string) bool { return !slices.Contains(d.Items, i) }) {
			if last, err := s.Store.Job(d.Job); err != nil || last.State != jobs.Skipped {
				continue
			}
		}
		j, err := s.foundJob(ctx, tg, w, name, isCtr, items)
		if err != nil {
			return err
		}
		if j != nil {
			js = append(js, j)
		}
	}
	jobs.Order(js)
	for _, j := range js {
		j.TargetID, j.Action, j.Trust, j.Guard, j.State = tid, "update", jobs.TrustScheduled, w.guard(), jobs.Preview
		j.When = jobs.When{Mode: jobs.ModeAt, At: s.now(), Length: foundWait}
		j.Set("by", "schedule")
		j.Set("found", "1")
		if err := s.Store.SaveJob(j); err != nil {
			return err
		}
		k := "os"
		if j.Kind == jobs.KindContainer {
			k = "c:" + j.Subject
		}
		done[k] = tried{j.ID, wait[k]}
		if err := save(); err != nil { // before it can run: a try that is not written down could repeat for ever
			s.Store.DeleteJob(j.ID)
			return err
		}
		if err := s.Engine.Arm(j, "schedule"); err != nil {
			return err
		}
	}
	return save()
}

// foundJob builds the job for one found update, or nil when a person has to do it.
func (s *Scheduler) foundJob(ctx context.Context, tg *store.Target, w Window, name string, isCtr bool, items []string) (*jobs.Job, error) {
	if isCtr {
		if !w.Containers {
			return nil, nil
		}
		p, err := s.PlanContainer(ctx, tg, name)
		if err != nil {
			return nil, err
		}
		if p.Manual != "" || p.Policy != jobs.PolicyAuto {
			return nil, nil
		}
		return &jobs.Job{Name: "Automatic update of " + name, Kind: jobs.KindContainer, Subject: name, Label: "Automatic update of container " + name + " on " + tg.Name, Params: p.Params()}, nil
	}
	if !w.OS || tg.Kind != "homeassistant" && tg.Config["helper"] != "1" {
		return nil, nil // a saved login may touch an operating system only through the helper
	}
	b := make([]byte, 4)
	rand.Read(b)
	p, err := PlanSystem(tg, patch.RebootNever, hex.EncodeToString(b), items)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", tg.Name, err)
	}
	p["self"] = s.Own(ctx, tg)
	return &jobs.Job{Name: "Automatic update of " + tg.Name, Kind: jobs.KindOS, Subject: tg.Name, Label: "Automatic update of " + tg.Name, Params: p}, nil
}

// foundOn is true while a system may install what a check finds.
func (w Window) foundOn(tg *store.Target) bool {
	return w.On && w.Found && tg.Mode() == jobs.TrustScheduled
}
