package web

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

// The Systems page: hosts, containers, VMs and LXCs in one table. A filter chip or a search narrows it,
// and a row opens a drawer with its numbers and the actions that are switched on for it.

type ctrlInfo struct {
	Docker                              bool
	TID                                 int64
	ID                                  string // container id
	Base                                string // /guests/{tid}/{node}/{type}/{vmid}
	Running                             bool
	Err                                 string
	Name, Kind, KindLabel, State, Image string
}

type sysRow struct {
	N         int
	Kind      string // host, container, vm, lxc
	KindLabel string
	Name      string
	Sub       string // type of host, or image
	Host      string
	HostID    int64
	Group     string
	State     string // dot class
	StateText string
	C         *card // set on host rows
	R         checks.Resource
	HasRes    bool
	Ctl       *ctrlInfo
	GroupHead bool
	Patchable bool
	PatchOn   bool
}

type sysChip struct{ Key, Label string }

var sysChips = []sysChip{{"all", "All"}, {"hosts", "Hosts"}, {"containers", "Containers"}, {"vms", "VMs"}, {"lxcs", "LXCs"}}

func kindFor(resType string) (kind, label string) {
	switch resType {
	case "container":
		return "container", "Container"
	case "qemu":
		return "vm", "VM"
	case "lxc":
		return "lxc", "LXC"
	}
	return "", ""
}

var chipKind = map[string]string{"hosts": "host", "containers": "container", "vms": "vm", "lxcs": "lxc"}

func (s *Server) systemsPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.renderSystems(w, r, ses, "", 200)
}

// liveControls looks up the running containers and guests of systems that have control switched on, so a row can offer start, stop and power actions.
func (s *Server) liveControls(ctx context.Context) (map[string]*ctrlInfo, []string) {
	out := map[string]*ctrlInfo{}
	var errs []string
	for _, t := range s.controlTargets() {
		c2, cancel := context.WithTimeout(ctx, 10*time.Second)
		items, err := checks.DockerContainers(c2, dockerClient(), t.Config["url"])
		cancel()
		if err != nil {
			errs = append(errs, t.Name+": "+err.Error())
			continue
		}
		for _, c := range items {
			out["d|"+strconv.FormatInt(t.ID, 10)+"|"+c.Name] = &ctrlInfo{Docker: true, TID: t.ID, ID: c.ID, Running: c.State == "running", Name: c.Name, Kind: "container", KindLabel: "Container", State: c.State, Image: c.Image}
		}
	}
	for _, t := range s.guestTargets() {
		c2, cancel := context.WithTimeout(ctx, 10*time.Second)
		items, err := s.guestList(c2, t)
		cancel()
		if err != nil {
			errs = append(errs, t.Name+": "+err.Error())
			continue
		}
		for _, g := range items {
			if g.Template {
				continue
			}
			kind, label := kindFor(g.Type)
			out["g|"+strconv.FormatInt(t.ID, 10)+"|"+g.Name] = &ctrlInfo{TID: t.ID, Running: g.Status == "running", Name: g.Name, Kind: kind, KindLabel: label, State: g.Status,
				Base: "/guests/" + strconv.FormatInt(t.ID, 10) + "/" + g.Node + "/" + g.Type + "/" + strconv.Itoa(g.VMID)}
		}
	}
	return out, errs
}

func (s *Server) renderSystems(w http.ResponseWriter, r *http.Request, ses *Sess, errMsg string, status int) {
	cs, err := s.cards()
	if err != nil {
		s.fail(w, r, ses, 500, err.Error())
		return
	}
	sortCards(cs)
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	k := r.URL.Query().Get("k")
	if _, ok := chipKind[k]; !ok {
		k = "all"
	}
	live, ctlErrs := s.liveControls(r.Context())

	var rows []sysRow
	lastGroup := ""
	counts := map[string]int{}
	add := func(row sysRow) {
		counts["all"]++
		for key, kind := range chipKind {
			if kind == row.Kind {
				counts[key]++
			}
		}
		if k != "all" && chipKind[k] != row.Kind {
			return
		}
		if q != "" && !strings.Contains(strings.ToLower(row.Name+" "+row.Sub+" "+row.Host+" "+row.KindLabel), q) {
			return
		}
		row.N = len(rows) + 1
		row.GroupHead = row.Group != "" && row.Group != lastGroup
		lastGroup = row.Group
		rows = append(rows, row)
	}
	for _, g := range groupCards(cs) {
		for i := range g.Cards {
			c := g.Cards[i]
			st := map[string]string{"ok": "ok", "updates": "warn", "failed": "bad", "unchecked": ""}[c.Status]
			txt := map[string]string{"ok": "up to date", "updates": plural(c.Pending, "update", "updates"), "failed": "check failed", "unchecked": "not checked"}[c.Status]
			add(sysRow{Kind: "host", KindLabel: "Host", Name: c.T.Name, Sub: c.Spec.Title, Host: "", HostID: c.T.ID, Group: g.Name, State: st, StateText: txt, C: &c, Patchable: patchable[c.T.Kind], PatchOn: c.T.PatchEnabled})
			used := map[*ctrlInfo]bool{}
			if c.R != nil {
				for _, res := range c.R.Resources {
					kind, label := kindFor(res.Type)
					if kind == "" {
						continue
					}
					ci := live[map[bool]string{true: "d", false: "g"}[kind == "container"]+"|"+strconv.FormatInt(c.T.ID, 10)+"|"+res.Name]
					used[ci] = true
					add(sysRow{Kind: kind, KindLabel: label, Name: res.Name, Sub: res.Detail, Host: c.T.Name, HostID: c.T.ID, Group: g.Name,
						State: res.Status, StateText: res.Status, R: res, HasRes: true, Ctl: ci, C: &c})
				}
			}
			// containers and guests only the live lookup knows about (no check has run yet)
			var extra []*ctrlInfo
			for _, ci := range live {
				if ci.TID == c.T.ID && !used[ci] {
					extra = append(extra, ci)
				}
			}
			sort.Slice(extra, func(i, j int) bool { return extra[i].Name < extra[j].Name })
			for _, ci := range extra {
				add(sysRow{Kind: ci.Kind, KindLabel: ci.KindLabel, Name: ci.Name, Sub: ci.Image, Host: c.T.Name, HostID: c.T.ID, Group: g.Name,
					State: ci.State, StateText: ci.State, R: checks.Resource{Name: ci.Name, Status: ci.State}, HasRes: true, Ctl: ci, C: &c})
			}
		}
	}
	chips := make([]map[string]any, 0, len(sysChips))
	for _, ch := range sysChips {
		chips = append(chips, map[string]any{"Key": ch.Key, "Label": ch.Label, "N": counts[ch.Key], "On": ch.Key == k})
	}
	s.render(w, r, ses, "systems", status, map[string]any{
		"Title": "Systems", "Rows": rows, "Chips": chips, "K": k, "Q": q, "Total": counts["all"], "CtlErrs": ctlErrs,
		"Specs": specList, "Host": r.URL.Query().Get("add") == "host", "Flash": flashFrom(r), "Error": errMsg,
		"Local": !strings.HasPrefix(ses.User.Name, "oidc:"), "AnyHosts": len(cs) > 0,
	})
}
