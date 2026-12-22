package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

func TestStatusPage(t *testing.T) {
	h := newHarness(t)
	h.setupAdmin()
	tok := h.csrf("/")
	id, _ := h.st.CreateTarget("Rack", "proxmox", map[string]string{})
	now := time.Now()
	for i, cpu := range []float64{10, 40, 20} {
		h.st.AddSamples(id, now.Add(time.Duration(-(3-i))*time.Hour), []checks.Resource{{Name: "pve1", Type: "node", CPUPct: cpu, MemUsed: 5, MemMax: 10}})
	}
	h.st.AddHistory(now.Format("2006-01-02"), id, checks.Result{})
	for _, typ := range []string{"gauges", "historyfull"} {
		h.post("/board/add", url.Values{"csrf": {tok}, "type": {typ}})
	}
	c, body, _ := h.get("/")
	if c != 200 {
		t.Fatalf("status: %d", c)
	}
	for _, want := range []string{"pve1", "<polyline", `class="strip"`, "100% of 1 days", `value="50"`, "24-hour average"} {
		if !strings.Contains(body, want) {
			t.Errorf("status page lacks %q", want)
		}
	}
	if strings.Contains(body, "style=") {
		t.Error("inline styles would be blocked by the CSP")
	}
}
