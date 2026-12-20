package web

import (
	"strings"
	"testing"
)

// The sidebar has four work areas; patching and history live on the Overview, scripts and schedules
// share the Automation page, and VMs, LXCs and containers are tabs under Systems.
func TestNavigationLayout(t *testing.T) {
	h := newHarness(t)
	h.setupAdmin()
	h.st.CreateTarget("pve", "proxmox", map[string]string{"url": "https://pve.example:8006"})

	_, body, _ := h.get("/")
	side := body[strings.Index(body, `aria-label="Main"`):strings.Index(body, `class="tools"`)]
	for _, want := range []string{">Overview<", ">Systems<", ">Automation<", ">Alerts<", ">Settings<"} {
		if !strings.Contains(side, want) {
			t.Errorf("sidebar lacks %s", want)
		}
	}
	for _, gone := range []string{">Patching<", ">History<", ">Status<", ">Scripts<", ">Schedules<", ">Containers<", ">VMs and LXCs<"} {
		if strings.Contains(side, gone) {
			t.Errorf("sidebar still has %s", gone)
		}
	}
	for _, want := range []string{`id="patching"`, `id="history"`} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %s", want)
		}
	}

	for _, p := range []string{"/automation", "/schedules", "/scripts"} {
		_, body, _ := h.get(p)
		for _, want := range []string{`id="new-task"`, `id="new-script"`, `id="storage"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %s", p, want)
			}
		}
	}
	for _, p := range []string{"/systems", "/guests", "/containers"} {
		_, body, _ := h.get(p)
		if !strings.Contains(body, `class="subtabs"`) || !strings.Contains(body, `href="/guests"`) {
			t.Errorf("%s lacks the systems tabs", p)
		}
	}
}
