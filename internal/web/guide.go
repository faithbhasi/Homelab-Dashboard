package web

import (
	"context"
	"net/http"
	"strconv"
	"time"
)

// The first-run guide: four steps from an empty install to a working one, each with a button or a link, and a
// connection test for every system. The Overview shows a prompt for it until every step is done or the guide is
// dismissed. Nothing here changes a credential or a mode; it only checks and points.

type guideStep struct {
	Title, Text, Link, LinkText string
	Done                        bool
}

type guideSys struct {
	ID         int64
	Name, Kind string
	State      string // ok, failed, unchecked
	Detail     string
	Checked    time.Time
}

func (s *Server) guideSteps() (steps []guideStep, systems []guideSys) {
	cs, _ := s.cards()
	chans, _ := s.Store.Channels()
	allOK := len(cs) > 0
	for _, c := range cs {
		g := guideSys{ID: c.T.ID, Name: c.T.Name, Kind: c.Spec.Title, State: "unchecked"}
		if c.R != nil {
			g.Checked = c.R.Checked
			if c.R.OK {
				g.State = "ok"
			} else {
				g.State, g.Detail = "failed", c.R.Err
			}
		}
		if g.State != "ok" {
			allOK = false
		}
		systems = append(systems, g)
	}
	steps = []guideStep{
		{Title: "Add a system", Text: "A Proxmox host, TrueNAS, Home Assistant, a Linux machine or Docker. Each one uses a read-only credential.", Link: "/systems/new", LinkText: "Add a system", Done: len(cs) > 0},
		{Title: "Test the connection", Text: "Run one check on each system and see the answer. A failed check says why in plain words.", Link: "/start", LinkText: "Test below", Done: allOK},
		{Title: "Set your address", Text: "The external URL (for example https://lighthouse.example.net) lets alerts link straight to the update dialog.", Link: "/settings", LinkText: "Open Settings", Done: s.Store.Setting("external_url", "") != ""},
		{Title: "Add an alert channel", Text: "Get told when a new update appears or a check starts failing, on ntfy, Telegram, email and more.", Link: "/settings/alerts", LinkText: "Add a channel", Done: len(chans) > 0},
	}
	return
}

// guidePending says whether the Overview should still offer the guide, and how far along it is.
func (s *Server) guidePending() (pending bool, done, total int) {
	if s.Store.Setting("guide_done", "") == "1" {
		return false, 0, 0
	}
	steps, _ := s.guideSteps()
	for _, st := range steps {
		if st.Done {
			done++
		}
	}
	return done < len(steps), done, len(steps)
}

func (s *Server) guidePage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.renderGuide(w, r, ses, 0, "", 200)
}

func (s *Server) renderGuide(w http.ResponseWriter, r *http.Request, ses *Sess, tested int64, msg string, status int) {
	steps, systems := s.guideSteps()
	s.render(w, r, ses, "start", status, map[string]any{"Title": "Get started", "Steps": steps, "Systems": systems, "Tested": tested, "Msg": msg,
		"Dismissed": s.Store.Setting("guide_done", "") == "1", "Flash": flashFrom(r)})
}

// guideTest runs one check on one system and answers on the same page. It is a normal action: signed in is enough.
func (s *Server) guideTest(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if code, msg := s.act(r, ses); code != 0 {
		s.fail(w, r, ses, code, msg)
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if _, err := s.Store.Target(id); err != nil {
		s.fail(w, r, ses, 404, "No such system.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if _, err := s.Runner.ScanOne(ctx, s.actor(ses), id); err != nil {
		s.renderGuide(w, r, ses, id, "A check is already running. Try again in a moment.", 409)
		return
	}
	s.renderGuide(w, r, ses, id, "", 200)
}

func (s *Server) guideDismiss(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.Store.SetSetting("guide_done", map[bool]string{true: "", false: "1"}[r.FormValue("undo") == "1"])
	redirect(w, r, "/")
}
