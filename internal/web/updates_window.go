package web

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Maintenance windows and the Proxmox snapshot token. Saving either falls
// under its switch in Settings > Security. Switching a window off never asks.

var winDayNames = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
var winDayLabels = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}

type dayBox struct {
	Name, Label string
	On          bool
}

func dayBoxes(mask int) []dayBox {
	order := []int{1, 2, 3, 4, 5, 6, 0} // Monday first
	var out []dayBox
	for _, i := range order {
		out = append(out, dayBox{winDayNames[i], winDayLabels[i], mask&(1<<i) != 0})
	}
	return out
}

// syncWindow keeps a system's scheduled jobs in step after a mode, policy or window change.
func (s *Server) syncWindow(r *http.Request, t *store.Target, actor string) {
	t, err := s.Store.Target(t.ID)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.Sched.SyncWindow(ctx, t, actor); err != nil {
		s.Store.Audit(actor, "window-sync-failed", t.Name+": "+err.Error())
	}
}

// autoText says when a system updates itself, or "" when it does not.
func autoText(t *store.Target) string {
	w := sched.WindowOf(t)
	switch {
	case !w.On || t.Mode() != jobs.TrustScheduled || w.Once && !w.At.After(time.Now()):
		return ""
	case w.Found:
		return "as soon as one is found"
	case w.Once:
		return "once, on " + w.At.Format("Mon 2 Jan 2006 at 15:04")
	}
	return (jobs.When{Mode: jobs.ModeWindow, Days: w.Days, Start: w.Start}).Text()
}

func windowFromForm(r *http.Request) (sched.Window, error) {
	w := sched.Window{On: r.FormValue("on") == "1", OS: r.FormValue("os") == "1", Containers: r.FormValue("ctr") == "1", Snapshot: r.FormValue("snapshot") == "1", Found: r.FormValue("when") == "found", All: r.FormValue("all") == "1",
		Start: strings.TrimSpace(r.FormValue("start"))}
	w.Late, _ = strconv.Atoi(r.FormValue("late"))
	if w.Late == 0 {
		w.Late = 10
	}
	w.BackupHours, _ = strconv.Atoi(r.FormValue("backup"))
	for i, n := range winDayNames {
		if r.FormValue("day_"+n) == "1" {
			w.Days |= 1 << i
		}
	}
	if r.FormValue("when") == "once" {
		w.Once = true
		at, err := formWhen(r, "at", time.Now())
		if err != nil {
			return w, fmt.Errorf("choose the date and time of the one-off window: %v", err)
		}
		w.At = at
		w.Start = at.Format("15:04")
	}
	return w, nil
}

func (s *Server) windowSave(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	t, err := s.Store.Target(id)
	if err != nil {
		s.fail(w, r, ses, 404, "No such system.")
		return
	}
	win, err := windowFromForm(r)
	if err != nil {
		s.renderUpdateSettings(w, r, ses, t, err.Error(), 400, nil)
		return
	}
	cfg := map[string]string{}
	for k, v := range t.Config {
		cfg[k] = v
	}
	if !win.On {
		if code, msg := s.act(r, ses); code != 0 {
			s.renderUpdateSettings(w, r, ses, t, msg, code, nil)
			return
		}
		cfg["win_on"] = ""
		sched.Window{}.Config(cfg)
		s.Store.UpdateTarget(t.ID, t.Name, cfg)
		s.syncWindow(r, t, s.actor(ses))
		s.Store.Audit(s.actor(ses), "window-off", t.Name)
		redirect(w, r, "/systems/"+itoa(t.ID)+"/updates"+flashParam("window-saved"))
		return
	}
	if t.NotifyOnly() {
		s.renderUpdateSettings(w, r, ses, t, "This system is locked to Notify only, so no window can run. Unlock it first.", 400, nil)
		return
	}
	if s.storedUser(t.ID) == "" {
		s.renderUpdateSettings(w, r, ses, t, "Updates that run by themselves need a saved login. Save one above first.", 400, nil)
		return
	}
	if t.Kind == "homeassistant" {
		win.OS = true // there is one thing to update
	}
	if win.Found && win.OS {
		why := ""
		switch {
		case t.Kind == "docker":
			why = "Lighthouse shows the system updates of a Docker host but does not install them as soon as it finds them, because an update of Docker can restart every container. Untick them here, or pick a weekly time."
		case !helperOK(t):
			why = "A saved login may update the operating system only through the helper on the machine. Press Credentials on the system, then Set up saved updates, and come back."
		}
		if why != "" {
			s.renderUpdateSettings(w, r, ses, t, why, 400, nil)
			return
		}
	}
	if err := win.Validate(time.Now()); err != nil {
		s.renderUpdateSettings(w, r, ses, t, err.Error(), 400, nil)
		return
	}
	if code, msg := s.guard(r, ses, "window-save", askSchedule); code != 0 {
		s.renderUpdateSettings(w, r, ses, t, msg, code, nil)
		return
	}
	win.Config(cfg)
	if err := s.Store.UpdateTarget(t.ID, t.Name, cfg); err != nil {
		s.renderUpdateSettings(w, r, ses, t, err.Error(), 500, nil)
		return
	}
	if !t.Mode().AtLeast(jobs.TrustScheduled) {
		s.Store.SetMode(t.ID, jobs.TrustScheduled) // saving a window is the opt-in; the step-up above covered it
	}
	s.syncWindow(r, t, s.actor(ses))
	what := "once at " + win.At.Format("2006-01-02 15:04")
	switch {
	case win.Found:
		what = "as soon as one is found"
		s.Runner.QueueScanOne(s.actor(ses), t.ID) // what already waits is picked up now, not at the next check
	case !win.Once:
		what = "weekly at " + win.Start
	}
	s.Store.Audit(s.actor(ses), "window-saved", fmt.Sprintf("%s: %s, OS %v, containers %v, backup %dh, snapshot %v", t.Name, what, win.OS, win.Containers, win.BackupHours, win.Snapshot))
	redirect(w, r, "/systems/"+itoa(t.ID)+"/updates"+flashParam("window-saved"))
}

// snapshotToken keeps the Proxmox token that may take snapshots, sealed, for the Proxmox system a
// guest runs on. Storing it needs the password and a code; erasing it does not.
func (s *Server) snapshotToken(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	t, err := s.Store.Target(id)
	if err != nil {
		s.fail(w, r, ses, 404, "No such system.")
		return
	}
	g := s.Sched.GuestOf(t)
	if t.Kind == "proxmox" && r.FormValue("action") == "remove" { // also when no guest is linked to it any more
		g = &sched.GuestRef{Proxmox: t}
	}
	if g == nil {
		s.renderUpdateSettings(w, r, ses, t, "Link this system to its Proxmox guest first (under SSH access).", 400, nil)
		return
	}
	key := sched.SnapshotCredKey(g.Proxmox.ID)
	if r.FormValue("action") == "remove" {
		if code, msg := s.act(r, ses); code != 0 {
			s.renderUpdateSettings(w, r, ses, t, msg, code, nil)
			return
		}
		s.Store.SetCred(key, "")
		s.Store.Audit(s.actor(ses), "snapshot-token-removed", g.Proxmox.Name)
		redirect(w, r, "/systems/"+itoa(t.ID)+"/updates"+flashParam("window-saved"))
		return
	}
	tid, sec := strings.TrimSpace(r.FormValue("token_id")), r.FormValue("token_secret")
	if tid == "" || sec == "" || strings.Contains(tid+sec, "\x00") {
		s.renderUpdateSettings(w, r, ses, t, "Enter the token ID (user@realm!name) and its secret.", 400, nil)
		return
	}
	if code, msg := s.guard(r, ses, "snapshot-token-store", askSaveLogin); code != 0 {
		s.renderUpdateSettings(w, r, ses, t, msg, code, nil)
		return
	}
	blob := []byte(tid + "\x00" + sec)
	sealed := s.Box.Seal(blob, store.CredAAD(key))
	secrets.Zero(blob)
	s.Store.SetCred(key, sealed)
	s.Store.Audit(s.actor(ses), "snapshot-token-stored", g.Proxmox.Name+": "+tid)
	redirect(w, r, "/systems/"+itoa(t.ID)+"/updates"+flashParam("window-saved"))
}
