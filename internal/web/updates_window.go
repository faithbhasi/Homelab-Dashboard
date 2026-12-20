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

// Maintenance windows and the Proxmox snapshot token. Both let Lighthouse act without being asked, so
// saving either needs the password and a fresh code. Switching a window off needs neither.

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

func windowFromForm(r *http.Request) (sched.Window, error) {
	w := sched.Window{On: r.FormValue("on") == "1", OS: r.FormValue("os") == "1", Containers: r.FormValue("ctr") == "1", Snapshot: r.FormValue("snapshot") == "1",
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
		at, err := time.ParseInLocation("2006-01-02T15:04", strings.TrimSpace(r.FormValue("at")), time.Local)
		if err != nil {
			return w, fmt.Errorf("choose the date and time of the one-off window")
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
		s.renderUpdateSettings(w, r, ses, t, "A window runs by itself, so it needs a stored login. Store one above first.", 400, nil)
		return
	}
	if err := win.Validate(time.Now()); err != nil {
		s.renderUpdateSettings(w, r, ses, t, err.Error(), 400, nil)
		return
	}
	if code, msg := s.stepUp(r, ses, "window-save"); code != 0 {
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
	if !win.Once {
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
	if code, msg := s.stepUp(r, ses, "snapshot-token-store"); code != 0 {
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
