package web

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Docker start and stop is opt-in per Docker system ("Allow start and stop" on its form). Every
// action needs the signed-in person's own password and a fresh authenticator code, typed for that
// action only. Nothing is remembered between actions.

func (s *Server) registerDockerRoutes() {
	s.mux.HandleFunc("GET /containers", s.protected(s.containersPage))
	s.mux.HandleFunc("POST /containers/{id}/{cid}/{action}", s.protected(s.containerAct))
}

// dockerClient is replaceable in tests.
var dockerClient = func() *http.Client { return checks.HTTPClient(nil, 60*time.Second) }

type ctrGroup struct {
	T     *store.Target
	Items []checks.Container
	Err   string
}

func (s *Server) controlTargets() []*store.Target {
	ts, _ := s.Store.Targets()
	var out []*store.Target
	for _, t := range ts {
		if t.Kind == "docker" && t.Config["control"] == "1" {
			out = append(out, t)
		}
	}
	return out
}

func (s *Server) containersPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.renderContainers(w, r, ses, "", 200)
}

func (s *Server) renderContainers(w http.ResponseWriter, r *http.Request, ses *Sess, errMsg string, status int) {
	var groups []ctrGroup
	for _, t := range s.controlTargets() {
		g := ctrGroup{T: t}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		items, err := checks.DockerContainers(ctx, dockerClient(), t.Config["url"])
		cancel()
		if err != nil {
			g.Err = err.Error()
		}
		g.Items = items
		groups = append(groups, g)
	}
	s.render(w, r, ses, "containers", status, map[string]any{
		"Title": "Containers", "Groups": groups, "Flash": flashFrom(r), "Error": errMsg,
		"Local": !strings.HasPrefix(ses.User.Name, "oidc:"),
	})
}

// isSelf stops Lighthouse from switching itself off (it could not be switched back on from here).
func isSelf(c checks.Container) bool {
	if c.Name == "lighthouse" {
		return true
	}
	h, _ := os.Hostname()
	return h != "" && len(h) >= 12 && strings.HasPrefix(c.ID, h)
}

// isProxy is the Docker socket proxy Lighthouse talks through. Stopping it would cut Lighthouse off
// from Docker, and starting it again is not possible from here.
func isProxy(c checks.Container) bool {
	n, i := strings.ToLower(c.Name), strings.ToLower(c.Image)
	return strings.Contains(n, "socket-proxy") || strings.Contains(n, "docker-proxy") || strings.Contains(i, "docker-socket-proxy")
}

func (s *Server) containerAct(w http.ResponseWriter, r *http.Request, ses *Sess) {
	tid, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	cid, action := r.PathValue("cid"), r.PathValue("action")
	t, err := s.Store.Target(tid)
	if err != nil || t.Kind != "docker" {
		s.fail(w, r, ses, 404, "No such Docker system.")
		return
	}
	if t.Config["control"] != "1" {
		s.fail(w, r, ses, 403, "Start and stop is switched off for this Docker system. Switch it on from the system's settings first.")
		return
	}
	if !checks.ValidContainerID(cid) || (action != "start" && action != "stop" && action != "restart") {
		s.fail(w, r, ses, 400, "That is not a container or an action Lighthouse knows.")
		return
	}
	if strings.HasPrefix(ses.User.Name, "oidc:") {
		s.renderContainers(w, r, ses, "Start and stop needs a local account with a password and an authenticator app. Single sign-on accounts cannot confirm it.", 403)
		return
	}
	ip, key := s.clientIP(r), "ctl:"+ses.User.Name
	if err := s.byUser.Allow(key); err != nil {
		s.renderContainers(w, r, ses, err.Error(), 429)
		return
	}
	if err := s.byIP.Allow(ip); err != nil {
		s.renderContainers(w, r, ses, err.Error(), 429)
		return
	}
	pw, code := r.FormValue("password"), strings.TrimSpace(r.FormValue("code"))
	ok := auth.Verify(pw, ses.User.Salt, ses.User.Hash, auth.Params{MemKiB: ses.User.MemKiB, Time: ses.User.Iters})
	if ok {
		_, ok = s.checkSecond(ses.User.ID, code)
	}
	if !ok {
		s.byUser.Fail(key)
		s.byIP.Fail(ip)
		s.Store.Audit(s.actor(ses), "container-"+action+"-denied", t.Name+": wrong password or code")
		s.renderContainers(w, r, ses, "The password or the authenticator code is not right (a code works once). Nothing was changed.", 401)
		return
	}
	// look the container up again: the name in the audit log must be the real one
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	cl := dockerClient()
	items, err := checks.DockerContainers(ctx, cl, t.Config["url"])
	var ct *checks.Container
	for i := range items {
		if items[i].ID == cid {
			ct = &items[i]
		}
	}
	if err != nil || ct == nil {
		s.renderContainers(w, r, ses, "That container was not found on "+t.Name+".", 404)
		return
	}
	if action != "start" && isSelf(*ct) {
		s.renderContainers(w, r, ses, "Lighthouse will not "+action+" itself. Use the Docker host for that.", 400)
		return
	}
	if action != "start" && isProxy(*ct) {
		s.renderContainers(w, r, ses, "Lighthouse will not "+action+" the Docker socket proxy it relies on. Use the Docker host for that.", 400)
		return
	}
	if err := checks.DockerControl(ctx, cl, t.Config["url"], cid, action); err != nil {
		s.Store.Audit(s.actor(ses), "container-"+action+"-failed", t.Name+"/"+ct.Name+": "+err.Error())
		s.renderContainers(w, r, ses, "Could not "+action+" "+ct.Name+": "+err.Error(), 502)
		return
	}
	s.Store.Audit(s.actor(ses), "container-"+action, t.Name+"/"+ct.Name)
	redirect(w, r, "/containers"+flashParam("ctr-"+action))
}
