package web

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
)

// The Systems page: hosts, containers, VMs and LXCs in one table. A filter chip or a search narrows it,
// and a row opens a drawer with its numbers and the actions that are switched on for it.

type ctrlInfo struct {
	Docker                              bool
	TID                                 int64
	ID                                  string // container id
	Base                                string // /guests/{tid}/{node}/{type}/{vmid}
	Running                             bool
	Keep                                bool // Lighthouse itself or its Docker proxy: the server refuses to stop or restart it
	Err                                 string
	Name, Kind, KindLabel, State, Image string
}

type sysRow struct {
	Restart   string // a system only: whether it waits for a restart, or why that is not known
	Kind      string // host, container, vm, lxc
	KindLabel string
	Name      string // the name Docker or Proxmox uses, which actions need
	Show      string // the name the owner gave it, if any
	ItemID    int64  // its row in the items table
	URL       string // its web page
	Gone      bool   // it was not in the last check
	Sub       string // the image of a container
	Host      string // what it runs on, "" for a machine of its own
	HostID    int64
	Group     string
	Sel       string // names the row: 12, 12:c:web, 12:g:pve1:qemu:100 or 12:i:7 (gone)
	Depth     int    // its level in the tree
	Kids      bool   // the rows below it are on it

	State     string // dot class: ok, warn, bad or ""
	StateText string
	StateKind string // running, waiting, stopped or ""
	Attn      int    // 0 needs the most attention

	R         checks.Resource
	C         *card
	Ctl       *ctrlInfo
	Patchable bool

	OSWait    int    // of a host: updates of the machine itself, without those of its containers
	UpdKind   string // pending, current, failed, local, off or ""
	Pending   int
	Sec       bool     // one of its pending updates is a security update
	Items     []string // this container's own pending image updates
	Issues    []string // this container's own check problems (registry denied, and so on)
	Checked   time.Time
	Checking  bool // its system is being checked again after a change
	Patched   time.Time
	PatchedBy string

	Logo int64 // the picture the owner chose for it, 0 for none

	HState, HUpd, HPatch HC // hover cards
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

// liveControls looks up the containers and guests of the systems that have control switched on, so a row can
// offer start, stop and restart. only limits it to these systems. They are asked at the same time: one that does
// not answer must not hold up the page for each of the others.
func (s *Server) liveControls(ctx context.Context, only ...int64) (map[string]*ctrlInfo, []string) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	out := map[string]*ctrlInfo{}
	var errs []string
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, t := range append(s.controlTargets(), s.guestTargets()...) {
		if len(only) > 0 && !slices.Contains(only, t.ID) {
			continue
		}
		wg.Go(func() {
			var cts []checks.Container
			var gs []checks.Guest
			var err error
			if t.Kind == "docker" {
				cts, err = checks.DockerContainers(ctx, dockerClient(), t.Config["url"])
			} else {
				gs, err = s.guestList(ctx, t)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, t.Name+": "+err.Error())
			}
			id := itoa(t.ID)
			for _, c := range cts {
				out["d|"+id+"|"+c.Name] = &ctrlInfo{Docker: true, TID: t.ID, ID: c.ID, Running: c.State == "running", Keep: isSelf(c) || isProxy(c), Name: c.Name, Kind: "container", KindLabel: "Container", State: c.State, Image: c.Image}
			}
			for _, g := range gs {
				if g.Template {
					continue
				}
				kind, label := kindFor(g.Type)
				name := g.Name + " (" + strconv.Itoa(g.VMID) + ")" // as the checks name it
				out["g|"+id+"|"+name] = &ctrlInfo{TID: t.ID, Running: g.Status == "running", Name: name, Kind: kind, KindLabel: label, State: g.Status,
					Base: "/guests/" + id + "/" + g.Node + "/" + g.Type + "/" + strconv.Itoa(g.VMID)}
			}
		})
	}
	wg.Wait()
	slices.Sort(errs)
	return out, errs
}
