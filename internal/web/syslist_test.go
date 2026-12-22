package web

import (
	"context"
	"net/http/httptest"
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

func TestSystemsListRowsOpenInPlaceAndHaveTheColumns(t *testing.T) {
	h, _ := listHarness(t)
	_, body, _ := h.get("/systems")
	for _, want := range []string{`class="syslist`, `class="cat"`, `<details class="sysrow container">`, "<span>Name</span>", ">Type<", ">Where<", ">Status<", ">CPU<", ">RAM<", ">Disk<", ">Updates<", "Last updated", "Last checked", "Uptime", `class="rowmenu"`, `class="colpick"`} {
		if !strings.Contains(body, want) && !strings.Contains(body, strings.ReplaceAll(want, "<span>Name</span>", `class="nm">Name`)) {
			t.Errorf("systems page lacks %q", want)
		}
	}
	if strings.Contains(body, `class="modal drawer"`) || strings.Contains(body, `popovertarget="d1"`) {
		t.Error("the right-side drawer is replaced by an inline row")
	}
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
	if !strings.Contains(body, `class="pill bad" href="/updates/start?sel=1"`) || !strings.Contains(body, "security") {
		t.Error("a security update must be red")
	}
	if !strings.Contains(body, `class="pill updates" href="/updates/start?sel=1%3ac%3aweb"`) {
		t.Error("an ordinary update must be orange")
	}
}

func TestColumnChooserAndFiltersLiveInTheURL(t *testing.T) {
	h, _ := listHarness(t)
	_, body, _ := h.get("/systems?col=cpu&col=updates")
	if !strings.Contains(body, ">CPU<") || strings.Contains(body, ">RAM<") || strings.Contains(body, "Last checked</span>") {
		t.Error("only the chosen columns are drawn")
	}
	if !strings.Contains(body, `name="col" value="cpu" checked`) || strings.Contains(body, `name="col" value="ram" checked`) {
		t.Error("the chooser must show what is on")
	}
	if _, b, _ := h.get("/systems?state=stopped&group=0"); strings.Contains(b, ">web<") || !strings.Contains(b, ">db<") {
		t.Error("the state filter must keep only stopped rows")
	}
	v := parseSysView(httptest.NewRequest("GET", "/systems?col=cpu&col=bogus&sort=name", nil))
	if got := v.Query(); got != "col=cpu&sort=name" {
		t.Errorf("view as a query: %q", got)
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
	if !strings.Contains(body, `class="syslist`) || !strings.Contains(body, `name="sl_sort"`) {
		t.Fatal("the Overview must show the shared list with prefixed parameters")
	}
	// its filters do not clash with the apps search box
	_, body, _ = h.get("/?sl_state=stopped&sl_group=0&q=zzz")
	if !strings.Contains(body, `name="q" value="zzz"`) {
		t.Error("the apps search keeps its own q")
	}
	if strings.Contains(body, `name="sl_q" value="zzz"`) {
		t.Error("the list's own search must not pick up the apps search")
	}
	if !strings.Contains(body, `name="q" value="zzz">`) && !strings.Contains(body, `type="hidden" name="q"`) {
		t.Error("the list's form must keep the page's other parameters")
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

func TestSystemsPageGroupsByCategoryAndHostGroupingStaysAvailable(t *testing.T) {
	h, _ := listHarness(t)
	_, body, _ := h.get("/systems")
	i, j := strings.Index(body, ">Hosts <"), strings.Index(body, ">Containers <")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("the Systems page must show Hosts then Containers sections (%d %d)", i, j)
	}
	_, byHost, _ := h.get("/systems?group=1")
	if !strings.Contains(byHost, `class="hostgroup"`) || strings.Contains(byHost, `class="cat"`) {
		t.Error("group=1 must group under the host")
	}
}
