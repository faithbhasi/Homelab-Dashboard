package web

import (
	"strings"
	"testing"
)

// The rail has four items; every older page lives inside one of them and its old address redirects.
func TestNavigationLayout(t *testing.T) {
	h := newHarness(t)
	h.setupAdmin()
	h.st.CreateTarget("pve", "proxmox", map[string]string{"url": "https://pve.example:8006"})

	_, body, _ := h.get("/")
	i := strings.Index(body, `<aside class="rail"`)
	rail := body[i : i+strings.Index(body[i:], `class="railuser"`)]
	for _, want := range []string{">Overview<", ">Systems<", ">Automation<", ">Settings<"} {
		if !strings.Contains(rail, want) {
			t.Errorf("rail lacks %s", want)
		}
	}
	for _, gone := range []string{">Patching<", ">History<", ">Status<", ">Alerts<", ">Scripts<", ">Schedules<", ">Containers<", ">VMs and LXCs<", ">Credentials<", ">Audit<"} {
		if strings.Contains(rail, gone) {
			t.Errorf("rail still has %s", gone)
		}
	}
	for _, want := range []string{`id="patching"`, `id="history"`, `class="topbar"`, `popovertarget="jump"`} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %s", want)
		}
	}

	moved := map[string]string{"/alerts": "/settings/alerts", "/credentials": "/settings/credentials", "/audit": "/settings/audit",
		"/history": "/#history", "/status": "/#history", "/patch": "/automation?view=updates", "/schedules": "/automation", "/scripts": "/automation?view=scripts"}
	for from, to := range moved {
		if c, _, loc := h.get(from); c != 303 || loc != to {
			t.Errorf("%s: %d %q, want 303 to %q", from, c, loc, to)
		}
	}
	if _, _, loc := h.get("/alerts?m=saved"); loc != "/settings/alerts?m=saved" {
		t.Errorf("flash lost on redirect: %q", loc)
	}

	for _, p := range []string{"/settings", "/settings/appearance", "/settings/alerts", "/settings/credentials", "/settings/audit", "/settings/backup"} {
		c, body, _ := h.get(p)
		if c != 200 || !strings.Contains(body, `class="setnav"`) {
			t.Errorf("%s: %d, no settings sub-nav", p, c)
		}
	}
	for _, p := range []string{"/automation"} {
		_, body, _ := h.get(p)
		for _, want := range []string{`id="new-task"`, `id="new-script"`, `id="storage"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %s", p, want)
			}
		}
	}
	if _, body, _ := h.get("/systems"); !strings.Contains(body, `class="systools"`) || !strings.Contains(body, `popovertarget="d1"`) || !strings.Contains(body, `class="hostgroup"`) {
		t.Error("systems page lacks the toolbar, host groups or a row drawer")
	}
	for from, to := range map[string]string{"/containers": "/systems?k=containers", "/guests": "/systems?k=vms"} {
		if c, _, loc := h.get(from); c != 303 || loc != to {
			t.Errorf("%s: %d %q", from, c, loc)
		}
	}
}
