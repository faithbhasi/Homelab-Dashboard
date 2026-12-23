package web

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Which VM or LXC a system runs on. Lighthouse suggests one by its IP address; the owner decides. The answer
// is the id of the item, or "no".

func runsOnKey(tid int64) string { return "runs_on:" + itoa(tid) }

// canRunOn: Proxmox is the machine itself, so the tree can never loop.
func canRunOn(kind string) bool { return kind != "proxmox" }

func (s *Server) runsOn() map[int64]int64 {
	out := map[int64]int64{}
	ts, _ := s.Store.Targets()
	for _, t := range ts {
		if id, err := strconv.ParseInt(s.Store.Setting(runsOnKey(t.ID), ""), 10, 64); err == nil && canRunOn(t.Kind) {
			out[t.ID] = id
		}
	}
	return out
}

// machines are the VMs and LXCs a system could run on.
func (s *Server) machines() (out []store.Item) {
	its, _ := s.Store.Items(0)
	for _, i := range its {
		if (i.Kind == "qemu" || i.Kind == "lxc") && !i.Missing {
			out = append(out, i)
		}
	}
	return out
}

type runsOnHint struct {
	T    *store.Target
	Item store.Item
	Addr string
}

// suggestRunsOn matches the address of each unanswered system with those of the guests. An address that more
// than one guest has (a Docker bridge) says nothing.
func (s *Server) suggestRunsOn() (out []runsOnHint) {
	ts, _ := s.Store.Targets()
	ms := s.machines()
	for _, t := range ts {
		if !canRunOn(t.Kind) || s.Store.Setting(runsOnKey(t.ID), "") != "" {
			continue
		}
		addr := guessAddr(t) // shortcut: only a typed IP address matches, resolve names if people miss it
		var hit []store.Item
		for _, m := range ms {
			if addr != "" && slices.Contains(m.Detected.Addrs, addr) {
				hit = append(hit, m)
			}
		}
		if len(hit) == 1 {
			out = append(out, runsOnHint{t, hit[0], addr})
		}
	}
	return out
}

func (s *Server) runsOnPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	t := s.credTarget(w, r, ses)
	if t == nil {
		return
	}
	if code, msg := s.act(r, ses); code != 0 {
		s.fail(w, r, ses, code, msg)
		return
	}
	val, name := "no", "its own machine"
	if v := r.FormValue("item"); v != "no" {
		id, _ := strconv.ParseInt(v, 10, 64)
		it, err := s.Store.Item(id)
		if err != nil || (it.Kind != "qemu" && it.Kind != "lxc") || !canRunOn(t.Kind) {
			s.fail(w, r, ses, 400, "Choose a VM or an LXC.")
			return
		}
		val, name = itoa(id), it.Name()
	}
	s.Store.SetSetting(runsOnKey(t.ID), val)
	s.Store.Audit(s.actor(ses), "runs-on", t.Name+": "+name)
	redirect(w, r, "/systems"+flashParam("saved"))
}
