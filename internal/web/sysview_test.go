package web

import (
	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
	"net/http/httptest"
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
	if got := (sysView{Sort: "attention", Group: true}).Query(); got != "" {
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

func TestAutomationListAndUpdatesViews(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	for _, p := range []string{"/automation", "/automation?f=failed&sort=name&q=x", "/automation?f=bogus&sort=bogus", "/automation?view=updates", "/automation?view=updates&updates=pending&mode=armed&sort=name"} {
		if c, body, _ := h.get(p); c != 200 || !strings.Contains(body, `aria-label="Automation views"`) {
			t.Errorf("%s: %d", p, c)
		}
	}
	if _, body, _ := h.get("/automation?view=updates"); !strings.Contains(body, "Recent patch and update jobs") {
		t.Error("updates view lacks the recent jobs")
	}
}
