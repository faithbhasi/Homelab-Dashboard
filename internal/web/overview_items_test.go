package web

import (
	"strings"
	"testing"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

func TestOverviewNamesContainers(t *testing.T) {
	c := card{Status: "updates", Pending: 1, R: &store.ResultRow{
		Pending:   []string{"adguard: tag -> newer"},
		Notes:     []string{"lighthouse: could not check ghcr.io/x/lighthouse:latest: denied", "tool: x is " + checks.BuiltLocallyMark + " so not checked"},
		Resources: []checks.Resource{{Name: "adguard", Type: "container"}, {Name: "lighthouse", Type: "container"}, {Name: "tool", Type: "container"}},
	}}
	if got := updateText(c); !strings.Contains(got, "adguard") {
		t.Fatalf("update text should name the container, got %q", got)
	}
	is := containerIssues(c)
	if len(is) != 1 || is[0].Name != "lighthouse" {
		t.Fatalf("want one issue for lighthouse, got %+v", is)
	}
}
