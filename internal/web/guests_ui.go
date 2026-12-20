package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Proxmox VM and LXC power control is opt-in per Proxmox system ("Allow power actions"). The stored
// token stays read-only: each action needs a second Proxmox API token that is typed for that action,
// used once and never stored, plus the signed-in person's password and a fresh authenticator code.

func (s *Server) registerGuestRoutes() {
	s.mux.HandleFunc("GET /guests", s.protected(s.guestsPage))
	s.mux.HandleFunc("POST /guests/{id}/{node}/{kind}/{vmid}/{action}", s.protected(s.guestAct))
}

var pveClient = func(cfg map[string]string) *http.Client {
	return checks.HTTPClient(runner.TLSFor(cfg), 60*time.Second)
}

type guestGroup struct {
	T     *store.Target
	Items []checks.Guest
	Err   string
}

func (s *Server) guestTargets() []*store.Target {
	ts, _ := s.Store.Targets()
	var out []*store.Target
	for _, t := range ts {
		if t.Kind == "proxmox" && t.Config["control"] == "1" {
			out = append(out, t)
		}
	}
	return out
}

func (s *Server) guestList(ctx context.Context, t *store.Target) ([]checks.Guest, error) {
	secret, err := s.Box.Open(t.SecretSealed, t.AAD())
	if err != nil {
		return nil, err
	}
	return checks.ProxmoxGuests(ctx, pveClient(t.Config), t.Config["url"], t.Config["token_id"], string(secret))
}

func (s *Server) guestsPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.renderGuests(w, r, ses, "", 200)
}

func (s *Server) renderGuests(w http.ResponseWriter, r *http.Request, ses *Sess, errMsg string, status int) {
	var groups []guestGroup
	for _, t := range s.guestTargets() {
		g := guestGroup{T: t}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		items, err := s.guestList(ctx, t)
		cancel()
		if err != nil {
			g.Err = err.Error()
		}
		g.Items = items
		groups = append(groups, g)
	}
	s.render(w, r, ses, "guests", status, map[string]any{
		"Title": "VMs and LXCs", "Groups": groups, "Flash": flashFrom(r), "Error": errMsg,
		"Local": !strings.HasPrefix(ses.User.Name, "oidc:"),
	})
}

func (s *Server) guestAct(w http.ResponseWriter, r *http.Request, ses *Sess) {
	tid, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	node, kind, action := r.PathValue("node"), r.PathValue("kind"), r.PathValue("action")
	vmid, _ := strconv.Atoi(r.PathValue("vmid"))
	t, err := s.Store.Target(tid)
	if err != nil || t.Kind != "proxmox" {
		s.fail(w, r, ses, 404, "No such Proxmox system.")
		return
	}
	if t.Config["control"] != "1" {
		s.fail(w, r, ses, 403, "Power actions are switched off for this Proxmox system. Switch them on from the system's settings first.")
		return
	}
	if !checks.PVEActions[action] || (kind != "qemu" && kind != "lxc") || vmid <= 0 {
		s.fail(w, r, ses, 400, "That is not a guest or an action Lighthouse knows.")
		return
	}
	if code, msg := s.act(r, ses); code != 0 {
		s.renderGuests(w, r, ses, msg, code)
		return
	}
	tokID, tokSecret := strings.TrimSpace(r.FormValue("token_id")), strings.TrimSpace(r.FormValue("token_secret"))
	if tokID == "" || tokSecret == "" {
		s.renderGuests(w, r, ses, "Type the Proxmox API token ID and secret for this action. Nothing was changed.", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	// look the guest up again: the name in the audit log must be the real one
	items, err := s.guestList(ctx, t)
	var g *checks.Guest
	for i := range items {
		if items[i].VMID == vmid && items[i].Node == node && items[i].Type == kind {
			g = &items[i]
		}
	}
	if err != nil || g == nil {
		s.renderGuests(w, r, ses, "That guest was not found on "+t.Name+".", 404)
		return
	}
	label := t.Name + "/" + g.Name + " (" + strconv.Itoa(g.VMID) + ")"
	if err := checks.ProxmoxControl(ctx, pveClient(t.Config), t.Config["url"], *g, action, tokID, tokSecret); err != nil {
		s.Store.Audit(s.actor(ses), "guest-"+action+"-failed", label+": "+err.Error())
		s.renderGuests(w, r, ses, "Could not "+action+" "+g.Name+": "+err.Error(), 502)
		return
	}
	s.Store.Audit(s.actor(ses), "guest-"+action, label)
	redirect(w, r, "/guests"+flashParam("guest-"+action))
}
