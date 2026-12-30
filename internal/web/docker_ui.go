package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Docker start and stop is opt-in per Docker system ("Allow starting and stopping containers" on its form). Every
// action needs the signed-in person's own password and a fresh authenticator code, typed for that
// action only. Nothing is remembered between actions.

func (s *Server) registerDockerRoutes() {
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

func (s *Server) renderContainers(w http.ResponseWriter, r *http.Request, ses *Sess, errMsg string, status int) {
	s.renderSystems(w, r, ses, errMsg, status)
}

// noAnswer says why nothing was done when a machine could not be asked. A machine that is off is not one that lost its
// containers or guests.
func noAnswer(name string, err error) string {
	var down *url.Error
	if errors.As(err, &down) {
		return name + " does not answer, so nothing was changed. Is the machine on? (" + down.Err.Error() + ")"
	}
	return "Lighthouse could not read " + name + ", so nothing was changed: " + err.Error()
}

func isSelf(c checks.Container) bool  { return checks.IsSelf(c) }
func isProxy(c checks.Container) bool { return checks.IsProxy(c) }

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
	if code, msg := s.guard(r, ses, "container_"+action, powerAsk(action)...); code != 0 {
		s.renderContainers(w, r, ses, msg, code)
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
	if err != nil {
		msg := noAnswer(t.Name, err)
		s.Store.Audit(s.actor(ses), "container-"+action+"-failed", msg)
		s.renderContainers(w, r, ses, msg, 502)
		return
	}
	if ct == nil {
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
	typed := r.FormValue("ssh_password") != "" || r.FormValue("ssh_key") != ""
	s.rememberUser(t.ID, r.FormValue("ssh_user"))
	ssh, err := s.Sched.DockerPower(ctx, t, cid, action, func() (patch.Cred, error) {
		if typed || s.storedUser(t.ID) == "" {
			return sshCredFromForm(r)
		}
		return s.storedLogin(t.ID)
	})
	if err != nil {
		s.Store.Audit(s.actor(ses), "container-"+action+"-failed", t.Name+"/"+ct.Name+": "+err.Error())
		s.renderContainers(w, r, ses, "Could not "+action+" "+ct.Name+": "+err.Error(), 502)
		return
	}
	how := ""
	if ssh {
		how = " over SSH"
	}
	s.Store.Audit(s.actor(ses), "container-"+action, t.Name+"/"+ct.Name+how)
	s.afterChange(t.ID, "after container "+action)
	redirect(w, r, "/systems"+flashParam("ctr-"+action))
}
