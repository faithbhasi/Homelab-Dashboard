package runner

import (
	"slices"
	"strings"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// AlertEvent is one box under Settings, Alerts. Default is what counts before anybody touched it.
type AlertEvent struct {
	Group, Key, Label string
	Default           bool
}

// AlertEvents are the boxes, in the order of the page.
var AlertEvents = []AlertEvent{
	{"Sign-in", "signin", "Signs in", false},
	{"Sign-in", "signout", "Signs out", false},
	{"Sign-in", "signfail", "Wrong login or code", false},
	{"Sign-in", "security", "Security change", false},
	{"Looking for updates", "check", "Check ran", false},
	{"Looking for updates", "checkfail", "Check fails", true},
	{"Looking for updates", "updates", "Updates available", true},
	{"An app or system", "stopped", "Stops", false},
	{"An app or system", "started", "Starts", false},
	{"An app or system", "crashed", "Fails", false},
	{"An app or system", "down", "Not answering", false},
	{"An automatic update", "autorun", "Starts", false},
	{"An automatic update", "autook", "Succeeds", false},
	{"An automatic update", "autofail", "Fails or is skipped", true},
	{"Your update or job", "scheduled", "Is scheduled", false},
	{"Your update or job", "run", "Starts", false},
	{"Your update or job", "runok", "Succeeds", false},
	{"Your update or job", "runfail", "Fails or is skipped", true},
}

func AlertKey(event string) string { return "alert_on:" + event }

// AlertOn is true when the box of this event is ticked.
func AlertOn(st *store.Store, event string) bool {
	for _, e := range AlertEvents {
		if e.Key == event {
			return st.Setting(AlertKey(event), map[bool]string{true: "1", false: "0"}[e.Default]) == "1"
		}
	}
	return false
}

// wantsState is true when an alert needs to know what runs, also while nobody looks.
func (r *Runner) wantsState() bool {
	return slices.ContainsFunc([]string{"stopped", "started", "crashed", "down"}, func(k string) bool { return AlertOn(r.Store, k) })
}

// compared is what was last known of one system, so each change is told once.
type compared struct {
	apps  map[string]string // by type and name: started, stopped or crashed
	again map[string]bool   // failed before and seen running once: a crash loop also runs now and then
	fails int               // live polls in a row that got no answer
}

// appState is empty when it is not known.
func appState(x checks.Resource) string {
	switch {
	case x.Status == "unknown", x.Status == "":
		return ""
	case x.Failed != "":
		return "crashed"
	case x.Status == "running", x.Status == "online":
		return "started"
	}
	return "stopped"
}

// compare writes to the audit log what started, stopped or failed since the last reading; the alerts are sent
// from there. Call it before the reading is saved: after a restart of Lighthouse the saved one is the last known.
func (r *Runner) compare(t *store.Target, now []checks.Resource, live bool, failed error) {
	r.stateMu.Lock()
	defer r.stateMu.Unlock()
	if !r.wantsState() {
		r.states = nil // what happens until a box is ticked again is not news then
		return
	}
	if js, err := r.Store.ActiveJobs(); err != nil || slices.ContainsFunc(js, func(j *jobs.Job) bool {
		return j.TargetID == t.ID && (j.State == jobs.Running || j.State == jobs.Verifying)
	}) {
		return // an update stops and starts things by itself
	}
	c := r.states[t.ID]
	if c == nil {
		if r.states == nil {
			r.states = map[int64]*compared{}
		}
		c = &compared{again: map[string]bool{}}
		r.states[t.ID] = c
	}
	if failed != nil {
		if live {
			if c.fails++; c.fails == 2 { // one missed answer is often only a slow moment
				r.Store.Audit("system", "state-down", t.Name+": "+jobs.Redact(short(failed.Error())))
			}
		}
		return
	}
	if c.fails >= 2 {
		r.Store.Audit("system", "state-up", t.Name)
	}
	c.fails = 0
	apps, detail := states(now)
	if c.apps == nil {
		if rows, _ := r.Store.Results(); rows[t.ID] != nil {
			c.apps, _ = states(rows[t.ID].Resources)
		}
		if len(c.apps) == 0 {
			c.apps = apps
			return
		}
	}
	for k := range c.apps {
		if _, ok := apps[k]; !ok {
			apps[k] = "stopped" // removed
		}
	}
	keys := make([]string, 0, len(apps))
	for k := range apps {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		was, is := c.apps[k], apps[k]
		if is == "" || was == "crashed" && is == "started" && !c.again[k] {
			apps[k], c.again[k] = was, is != ""
			continue
		}
		delete(c.again, k)
		if was == is || was == "" && is == "stopped" {
			continue
		}
		_, name, _ := strings.Cut(k, "/")
		text := name + " on " + t.Name
		switch is {
		case "crashed":
			r.Store.Audit("system", "state-crashed", text+": "+detail[k])
		case "stopped":
			r.Store.Audit("system", "state-stopped", text)
		default:
			r.Store.Audit("system", "state-started", text)
		}
	}
	c.apps = apps
}

// states is the state of everything by type and name. Two guests with one name count as one, the worse state wins.
func states(rs []checks.Resource) (apps, detail map[string]string) {
	apps, detail = map[string]string{}, map[string]string{}
	rank := map[string]int{"started": 1, "stopped": 2, "crashed": 3}
	for _, x := range rs {
		if x.Type != "container" && x.Type != "qemu" && x.Type != "lxc" && x.Type != "node" {
			continue // pools and storage do not start and stop
		}
		k := x.Type + "/" + x.Name
		if s := appState(x); rank[s] >= rank[apps[k]] {
			apps[k], detail[k] = s, x.Failed
		}
	}
	return apps, detail
}

func short(s string) string {
	if s = strings.Join(strings.Fields(s), " "); len(s) > 200 {
		return strings.ToValidUTF8(s[:200], "") + "…"
	}
	return s
}
