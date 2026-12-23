package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

// listHarness adds one Docker host with a container that has a security update and one that is fine.
func listHarness(t *testing.T) (*harness, string) {
	h, tok, _ := listHarnessSec(t)
	return h, tok
}

// listHarnessSec is listHarness that also returns the TOTP secret, for tests that need a step-up.
func listHarnessSec(t *testing.T) (*harness, string, []byte) {
	h := newHarness(t)
	sec := h.login()
	tok := h.csrf("/systems")
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		return checks.Result{Checked: time.Now().Add(-time.Hour), System: kind, Installed: "Docker 29",
			Pending: []string{"web: newer image behind ghcr.io/x/web:latest", "libssl3 3.0.1 -> 3.0.2 (Debian-Security)"},
			Resources: []checks.Resource{
				{Name: "web", Type: "container", Status: "running", CPUPct: 12, MemUsed: 100 << 20, MemMax: 512 << 20},
				{Name: "db", Type: "container", Status: "exited"}}}
	}
	h.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"docker"}, "name": {"Docker-VM"}, "url": {"http://docker-proxy:2375"}, "action": {"save"}})
	h.post("/scan", url.Values{"csrf": {tok}})
	for i := 0; i < 100 && h.srv.Runner.Running(); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	return h, tok, sec
}

func TestUpdateBadgeOpensTheUpdateDialog(t *testing.T) {
	h, _ := listHarness(t)
	_, body, _ := h.get("/systems")
	if !strings.Contains(body, `href="/updates/start?sel=1"`) {
		t.Error("the host's badge must open the update dialog for the host")
	}
	if !strings.Contains(body, `href="/updates/start?sel=1%3ac%3aweb"`) {
		t.Error("a container's badge must open the dialog for that container")
	}
	if !strings.Contains(body, `class="hc upl sec" href="/updates/start?sel=1"`) || !strings.Contains(body, "security") {
		t.Error("a security update must be red")
	}
	if !strings.Contains(body, `class="hc upl" href="/updates/start?sel=1%3ac%3aweb"`) {
		t.Error("an ordinary update must be orange")
	}
}

func TestFiltersLiveInTheURL(t *testing.T) {
	h, _ := listHarness(t)
	if _, b, _ := h.get("/systems?state=stopped"); strings.Contains(b, `<b class="nmt">web</b>`) || !strings.Contains(b, `<b class="nmt">db</b>`) {
		t.Error("the state filter must keep only stopped rows and the machine they are on")
	}
}

func TestOverviewHasTheSystemsListAtTheBottomOfTheDefaultLayout(t *testing.T) {
	p, _ := presetFor("default")
	last := p.Items[len(p.Items)-1]
	if last.Type != "syslist" {
		t.Fatalf("the list belongs at the bottom, got %q", last.Type)
	}
	for _, it := range p.Items[:len(p.Items)-1] {
		if it.Y >= last.Y {
			t.Errorf("%s sits below the list", it.Type)
		}
	}
	h, tok := listHarness(t)
	h.post("/board/preset", url.Values{"csrf": {tok}, "preset": {"default"}})
	_, body, _ := h.get("/")
	if !strings.Contains(body, `class="systbl`) || !strings.Contains(body, "sl_sort=name") {
		t.Fatal("the Overview must show the shared table with prefixed parameters")
	}
	// sorting it keeps the apps search
	_, body, _ = h.get("/?q=zzz")
	if !strings.Contains(body, `href="/?q=zzz&amp;sl_dir=asc&amp;sl_sort=name"`) {
		t.Error("a heading of the table must keep the page's other parameters")
	}
}

func TestAppTileNameAndSearchBoxCSS(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	_, css, _ := h.get("/static/style.css")
	for _, want := range []string{".agrid .app .patchlink{order:5;flex:1 0 100%", ".agrid .app .open{flex:1 1 3rem}", ".search input,.search button{align-self:center"} {
		if !strings.Contains(css, want) {
			t.Errorf("css lacks %q", want)
		}
	}
}
