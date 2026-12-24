package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// The ⋯ menu of a container, VM or LXC row opens these small pages, so Restart, Stop, Shut down and
// Reboot ask for the password and a fresh authenticator code on a page of their own (the drawer of a
// row has the same buttons for people who already have it open). The page only collects the codes: the
// action itself is the existing POST of containerAct or guestAct, which checks them again.

func (s *Server) registerRowPowerRoutes() {
	s.mux.HandleFunc("GET /containers/{id}/{cid}/{action}", s.protected(s.containerConfirm))
	s.mux.HandleFunc("GET /guests/{id}/{node}/{kind}/{vmid}/{action}", s.protected(s.guestConfirm))
}

var rowActionLabels = map[string]string{"restart": "Restart", "stop": "Stop", "start": "Start", "shutdown": "Shut down", "reboot": "Reboot"}

func (s *Server) rowConfirm(w http.ResponseWriter, r *http.Request, ses *Sess, post, action string, proxmox bool, warn string, ssh map[string]any) {
	name := strings.TrimSpace(r.URL.Query().Get("n"))
	if len(name) > 80 || name == "" {
		name = "this system"
	}
	label := rowActionLabels[action]
	s.render(w, r, ses, "rowpower", 200, map[string]any{"Title": label + " " + name, "Post": post, "Label": label, "Name": name, "Proxmox": proxmox,
		"Warn": warn, "SSH": ssh, "NeedMFA": action != "start", "SSO": strings.HasPrefix(ses.User.Name, "oidc:"), "Next": localPath(r.URL.Query().Get("next"), "/systems"), "Bad": action == "stop"})
}

func (s *Server) containerConfirm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	tid, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	cid, action := r.PathValue("cid"), r.PathValue("action")
	t, err := s.Store.Target(tid)
	if err != nil || t.Kind != "docker" || !checks.ValidContainerID(cid) || (action != "start" && action != "stop" && action != "restart") {
		s.fail(w, r, ses, 404, "No such container or action.")
		return
	}
	if t.Config["control"] != "1" {
		s.fail(w, r, ses, 403, "Start and stop is switched off for this Docker system. Switch it on from the system's settings first.")
		return
	}
	warn := ""
	switch action {
	case "stop":
		warn = "The container stops and stays stopped until someone starts it."
	case "restart":
		warn = "The container stops and starts again. Whatever it serves is unavailable for a moment."
	}
	s.rowConfirm(w, r, ses, "/containers/"+r.PathValue("id")+"/"+cid+"/"+action, action, false, warn, s.dockerSSH(r.Context(), t))
}

func (s *Server) guestConfirm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	tid, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	action := r.PathValue("action")
	t, err := s.Store.Target(tid)
	if err != nil || t.Kind != "proxmox" || (r.PathValue("kind") != "qemu" && r.PathValue("kind") != "lxc") || rowActionLabels[action] == "" || action == "restart" {
		s.fail(w, r, ses, 404, "No such guest or action.")
		return
	}
	if t.Config["control"] != "1" {
		s.fail(w, r, ses, 403, "Power actions are switched off for this Proxmox system. Switch them on from the system's settings first.")
		return
	}
	warn := map[string]string{"shutdown": "The guest is asked to power off cleanly.", "reboot": "The guest is asked to restart cleanly.",
		"stop": "This cuts the power at once and can lose unsaved data."}[action]
	post := "/guests/" + r.PathValue("id") + "/" + r.PathValue("node") + "/" + r.PathValue("kind") + "/" + r.PathValue("vmid") + "/" + action
	s.rowConfirm(w, r, ses, post, action, true, warn, nil)
}

// dockerSSH is what the question says about the way it will be done, or nil when the socket proxy allows it.
func (s *Server) dockerSSH(ctx context.Context, t *store.Target) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if !checks.DockerReadOnly(ctx, dockerClient(), t.Config["url"]) {
		return nil
	}
	_, user := s.guessLogin(t)
	addr, _, err := sched.SSHEndpoint(t)
	return map[string]any{"Addr": addr, "Confirmed": err == nil, "Saved": s.storedUser(t.ID), "User": user, "ID": t.ID}
}
