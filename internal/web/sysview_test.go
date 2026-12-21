package web

import (
	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestSystemsViewParsesAndFilters(t *testing.T) {
	r := httptest.NewRequest("GET", "/systems?q=web&type=container&sort=bogus&group=0&group=1&compact=1&host=3", nil)
	v := parseSysView(r)
	if v.Sort != "attention" || !v.Group || !v.Compact || v.Host != 3 || v.Type != "container" {
		t.Fatalf("parsed %+v", v)
	}
	row := sysRow{Name: "webapp", Kind: "container", KindLabel: "Container", HostID: 3, UpdKind: "pending"}
	if !v.match(row) {
		t.Error("should match")
	}
	row.Kind = "vm"
	if v.match(row) {
		t.Error("type filter ignored")
	}
	if got := (sysView{Sort: "attention", ByType: true}).Query(); got != "" {
		t.Errorf("defaults must leave the query empty, got %q", got)
	}
}

func TestContainerUpdatesLandOnTheirOwnRow(t *testing.T) {
	h := newHarness(t)
	c := card{T: &store.Target{ID: 1, Name: "Docker-VM", Kind: "docker"}, Status: "updates", Pending: 1,
		R: &store.ResultRow{
			Pending:   []string{"homedash: newer image behind ghcr.io/x/homarr:latest"},
			Notes:     []string{"meettunes: could not check meettunes:latest: UNAUTHORIZED", "docker live-restore: disabled"},
			Resources: []checks.Resource{{Name: "homedash", Type: "container", Status: "running"}, {Name: "meettunes", Type: "container", Status: "exited"}, {Name: "firefox", Type: "container", Status: "running"}},
		}}
	g := h.srv.buildSystems([]card{c}, nil)[0]
	got := map[string]sysRow{}
	for _, ch := range g.Children {
		got[ch.Name] = ch
	}
	if got["homedash"].UpdKind != "pending" || got["homedash"].Pending != 1 || len(got["homedash"].Items) != 1 {
		t.Errorf("homedash: %+v", got["homedash"])
	}
	if got["meettunes"].UpdKind != "failed" || len(got["meettunes"].Issues) != 1 {
		t.Errorf("meettunes: %+v", got["meettunes"])
	}
	if got["firefox"].UpdKind != "current" || got["firefox"].Pending != 0 {
		t.Errorf("firefox: %+v", got["firefox"])
	}
	if g.Host.Pending != 1 {
		t.Errorf("the host keeps the roll-up count, got %d", g.Host.Pending)
	}
}

func TestLocallyBuiltContainerIsNotAFailure(t *testing.T) {
	h := newHarness(t)
	c := card{T: &store.Target{ID: 1, Name: "Docker-VM", Kind: "docker"}, Status: "ok",
		R: &store.ResultRow{
			Notes:     []string{"lighthouse: lighthouse:latest is built locally (no registry image to compare), so it is not checked"},
			Resources: []checks.Resource{{Name: "lighthouse", Type: "container", Status: "running"}},
		}}
	g := h.srv.buildSystems([]card{c}, nil)[0]
	if got := g.Children[0]; got.UpdKind != "local" || len(got.Issues) != 0 {
		t.Errorf("want local with no issues, got %+v", got)
	}
}

func TestAutomationListAndUpdatesViews(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	for _, p := range []string{"/automation", "/automation?f=failed&sort=name&q=x", "/automation?f=bogus&sort=bogus", "/automation?view=updates", "/automation?view=updates&updates=pending&mode=armed&sort=name"} {
		if c, body, _ := h.get(p); c != 200 || !strings.Contains(body, `aria-label="Automation views"`) {
			t.Errorf("%s: %d", p, c)
		}
	}
	if _, body, _ := h.get("/automation?view=jobs"); !strings.Contains(body, "Nothing has run yet") {
		t.Error("jobs view lacks its empty state")
	}
}

func TestHoverCardMarkup(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	c := card{T: &store.Target{ID: 1, Name: "Docker-VM", Kind: "docker"}, Status: "failed", Spec: specs["docker"],
		R: &store.ResultRow{Err: "ssh: connection refused", Pending: []string{"a", "b", "c", "d", "e", "f", "g"}}}
	g := h.srv.buildSystems([]card{c}, nil)[0]
	hc := g.Host.HState
	if hc.Title != "Last check failed" || len(hc.Rows) < 3 {
		t.Fatalf("failed-check card: %+v", hc)
	}
	var why string
	for _, r := range hc.Rows {
		if r.K == "Why" {
			why = r.V
		}
	}
	if why != "ssh: connection refused" {
		t.Errorf("the reason is missing: %+v", hc.Rows)
	}
	up := hcd("x", "7 updates").withItems(c.R.Pending)
	if len(up.Items) != 5 || up.More != 2 {
		t.Errorf("first five and +2 more, got %d and %d", len(up.Items), up.More)
	}
	_, body, _ := h.get("/systems")
	for _, bad := range []string{` style=`, `<script>`, `onmouseover=`} {
		if strings.Contains(body, bad) {
			t.Errorf("page contains %q", bad)
		}
	}
	// every aria-describedby points at a tooltip that exists
	for _, m := range regexp.MustCompile(`aria-describedby="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		if !strings.Contains(body, `role="tooltip" id="`+m[1]+`"`) {
			t.Errorf("describedby %s has no tooltip", m[1])
		}
	}
}
