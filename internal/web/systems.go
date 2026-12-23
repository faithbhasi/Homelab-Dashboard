package web

import (
	"context"
	"strconv"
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
	Name      string // the name Docker or Proxmox uses, which actions need
	Show      string // the name the owner gave it, if any
	ItemID    int64  // its row in the items table
	URL       string // its web page
	Gone      bool   // it was not in the last check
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
	Patchable bool
	PatchOn   bool
	// for filters and sort
	Pending             int
	Checked             time.Time
	Mode                string
	ModeLabel           string
	Policy              string // containers: auto, manual, never (shown once the policy lookup exists)
	Sel                 string // the value a checkbox sends: 12, 12:c:web or 12:g:pve1:qemu:100
	Attn                int    // 0 needs the most attention
	StateKind           string // running, stopped, down or ""
	UpdKind             string // pending, current, failed or "" (a host's; its guests inherit it)
	Log                 []AuditLine
	Items               []string // this container's own pending image updates
	Issues              []string
	HState, HUpd, HMode HC // hover cards
	// this container's own check problems (registry denied, and so on)
	RO       bool      // the Overview copy of the list: it shows, it does not act
	LastUpd  time.Time // when its updates last went through
	Trend    string    // polyline of its CPU over the last day
	Checking bool      // its system is being checked again after a change
	Sec      bool      // one of its pending updates is a security update
}

// AuditLine is one recent entry about a system, shown in its drawer.
type AuditLine struct {
	When   time.Time
	Action string
	Detail string
}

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
