package web

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

func TestOffIsGreyAndFailedIsRed(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	id, _ := h.st.CreateTarget("Docker-VM", "docker", map[string]string{"url": "http://proxy:2375"})
	state, failed := "exited", ""
	h.srv.Runner.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		return checks.Result{Checked: time.Now(), Pending: []string{"notes: newer image behind notes:1"}, Resources: []checks.Resource{
			{Name: "notes", Type: "container", Status: state, Failed: failed, DiskUsed: 2 << 30, DiskMax: 100 << 30}, {Name: "web", Type: "container", Status: "running", MemUsed: 3 << 30, MemMax: 8 << 30},
			{Name: "ai", Type: "container", Status: "running", MemUsed: 1 << 30, MemMax: 2 << 30}}}
	}
	h.srv.saveApps([]App{{ID: 1, Name: "Notes", URL: "http://127.0.0.1:1", System: id, Container: "notes", Check: true}})
	look := func(dot, word, upd string, health ...string) {
		t.Helper()
		h.post("/scan", url.Values{"csrf": {tok}})
		for i := 0; i < 200 && h.srv.Runner.Running(); i++ {
			time.Sleep(10 * time.Millisecond)
		}
		_, sys, _ := h.get("/systems")
		if !regexp.MustCompile(`(?s)<b class="nmt">notes</b>.{0,400}?<span class="dot ` + dot + `"></span>` + word + `.{0,999}?<td class="c-upd">[^\n]*\n?[^\n]*` + upd).MatchString(sys) {
			t.Errorf("row of notes: want %s, %s, %s", dot, word, upd)
		}
		if !strings.Contains(sys, "2.0 GB (2%)") {
			t.Error("no disk use")
		}
		_, home, _ := h.get("/")
		if !strings.Contains(plain(home), "Disk 2.0 GB of 100.0 GB") {
			t.Error("the tile lacks the disk")
		}
		if !regexp.MustCompile(`(?s)data-name="Notes .{0,900}?<i class="dot ` + dot + `">`).MatchString(home) {
			t.Errorf("the tile must be %s", dot)
		}
		for _, w := range health {
			if !strings.Contains(plain(home), w) {
				t.Errorf("health lacks %q", w)
			}
		}
	}
	look("off", "Stopped", `<span class="mut">-</span>`, "0 updates waiting", "0 problems", "1 off")
	state, failed = "exited", "exited with code 1"
	look("bad", "Failed", "1 available", "1 problem")
	state, failed = "running", ""
	h.srv.saveApps([]App{{ID: 1, Name: "Notes", URL: "http://127.0.0.1:1", System: id, Container: "notes"}})
	look("warn", "Running", "1 available", "1 update waiting", "0 problems")

	// a machine is measured against its own memory, not against the limit of one container
	_, sys, _ := h.get("/systems")
	if !strings.Contains(sys, `4.0 GB (50%) <small class="of">of 8.0 GB</small>`) {
		t.Error("the memory of the Docker host is wrong")
	}
	u := usageOf([]checks.Resource{{Type: "container", MemUsed: 1 << 30, MemMax: 2 << 30, HostMem: 8 << 30}, {Type: "container", MemUsed: 3 << 30, MemMax: 4 << 30, HostMem: 8 << 30}})
	if u.MemUsed != 4<<30 || u.MemMax != 8<<30 {
		t.Errorf("with a limit on every container: %d of %d", u.MemUsed, u.MemMax)
	}
	u = usageOf([]checks.Resource{{Type: "container", DiskUsed: 5, DiskMax: 100, HostDisk: 40}, {Type: "container", DiskUsed: 6, DiskMax: 100, HostDisk: 40}})
	if u.DiskUsed != 40 || u.DiskMax != 100 {
		t.Errorf("containers share image files, so the machine's own figure counts: %d of %d", u.DiskUsed, u.DiskMax)
	}
}
