package web

import (
	"context"
	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestRefreshUsageChoices(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	_, body, _ := h.get("/settings")
	for _, want := range []string{`<option value="0"`, `>Off<`, `Every minute`, `Every 3 minutes`, `Every 5 minutes`, `Every 15 minutes`, `name="sample_days"`, `24 hours`, `7 days`} {
		if !strings.Contains(body, want) {
			t.Errorf("Settings lacks %s", want)
		}
	}
	f := url.Values{"csrf": {tok}, "action": {"general"}, "group": {"limits"}, "live_every": {"0"}, "sample_days": {"7"}, "arm_hours": {"24"}, "hold_days": {"7"}, "session_hours": {"12"}}
	if c, _, _ := h.post("/settings", f); c != 303 {
		t.Fatalf("save Off: %d", c)
	}
	if h.srv.Runner.LiveOff() != true {
		t.Error("Off was not saved")
	}
	if h.st.SampleKeepDays() != 7 {
		t.Error("history keep time was not saved")
	}
	f.Set("sample_days", "30")
	if c, _, _ := h.post("/settings", f); c != 400 {
		t.Errorf("30 days of history must be refused, got %d", c)
	}
}

func TestRowMenuPowerPagesAskForTheCodes(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://127.0.0.1:1"})
	base := "/containers/" + itoa(id) + "/" + ctrID
	if c, _, _ := h.get(base + "/stop?n=web"); c != 403 {
		t.Fatalf("control off must be refused, got %d", c)
	}
	h.st.UpdateTarget(id, "VM", map[string]string{"url": "http://127.0.0.1:1", "control": "1"})
	for _, act := range []string{"restart", "stop"} {
		c, body, _ := h.get(base + "/" + act + "?n=web")
		if c != 200 || !strings.Contains(body, `name="lh_password"`) || !strings.Contains(body, `name="lh_code"`) || !strings.Contains(body, `action="`+base+"/"+act+`"`) {
			t.Errorf("%s page: %d, missing password, code or form action", act, c)
		}
	}
	if _, body, _ := h.get(base + "/start?n=web"); strings.Contains(body, "lh_code") {
		t.Error("Start must not ask for a code")
	}
	if c, _, _ := h.get(base + "/kill?n=web"); c != 404 {
		t.Errorf("unknown action: %d", c)
	}
}

func TestEveryOverviewEndsWithTheSystemsTable(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.st.SetSetting("board_v", "2")
	h.st.SetSetting("board_syslist", "")
	h.st.SetSetting("widgets", `[{"id":1,"type":"health"},{"id":2,"type":"attention"}]`)
	h.st.SetSetting("board_layout", `{"w1":{"x":0,"y":0,"w":12,"h":2},"w2":{"x":0,"y":2,"w":8,"h":4}}`)
	ws := h.srv.loadWidgets()
	last := ws[len(ws)-1]
	if last.Type != "syslist" {
		t.Fatalf("no systems table was added: %+v", ws)
	}
	if p := h.srv.savedPlaces()["w"+itoa(int64(last.ID))]; p.Y != 6 || p.W != 12 {
		t.Errorf("the table is not at the bottom, full width: %+v", p)
	}
	// a person who removes it keeps it removed
	h.st.SetSetting("widgets", `[{"id":1,"type":"health"}]`)
	if ws := h.srv.loadWidgets(); len(ws) != 1 {
		t.Errorf("a removed table came back: %+v", ws)
	}
}

func TestOverviewListIsReadOnlyAndSystemsPageActs(t *testing.T) {
	h, _ := listHarness(t)
	_, ov, _ := h.get("/")
	if !strings.Contains(ov, `class="syslist`) {
		t.Fatal("the Overview has no systems list")
	}
	for _, want := range []string{">Name<", ">Type<", ">Where<", ">Status<", ">CPU<", ">RAM<", ">Disk<", ">Updates<", "Last updated", "Last checked", "Uptime"} {
		if !strings.Contains(ov, want) {
			t.Errorf("Overview list lacks the column %s", want)
		}
	}
	if strings.Contains(ov, `class="rowmenu"`) || strings.Contains(ov, ">Actions<") {
		t.Error("the Overview list must not offer actions")
	}
	_, sy, _ := h.get("/systems")
	if !strings.Contains(sy, `class="rowmenu"`) || !strings.Contains(sy, "/static/sysdlg.js") {
		t.Error("the Systems page keeps its actions and opens details in a popup")
	}
}

func TestRowsDrawTheirCPUTrend(t *testing.T) {
	h, _ := listHarness(t)
	for i := 0; i < 20; i++ {
		h.st.AddSamplesEvery(1, time.Now().Add(-time.Duration(20-i)*30*time.Minute), []checks.Resource{{Name: "web", Type: "container", CPUPct: float64(5 + i%7)}}, 0)
	}
	if _, by := h.st.Samples(1, time.Now().Add(-24*time.Hour)); len(by["web"]) < 15 {
		t.Fatalf("samples were not stored: %v", by)
	}
	_, body, _ := h.get("/systems")
	if !strings.Contains(body, `aria-label="CPU of web, last day"`) {
		t.Error("the container row has no CPU graph")
	}
}

func TestResourcesWidgetListsTheBusiestFirst(t *testing.T) {
	h, _ := listHarness(t)
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		return checks.Result{Checked: time.Now(), System: kind, Resources: []checks.Resource{
			{Name: "quiet", Type: "container", Status: "running", CPUPct: 1, MemUsed: 10 << 20, MemMax: 100 << 20},
			{Name: "busy", Type: "qemu", Status: "running", CPUPct: 80, MemUsed: 3 << 30, MemMax: 4 << 30},
			{Name: "stopped", Type: "container", Status: "exited", CPUPct: 99}}}
	}
	tok := h.csrf("/systems")
	h.post("/scan", url.Values{"csrf": {tok}})
	for i := 0; i < 100 && h.srv.Runner.Running(); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	h.st.SetSetting("widgets", `[{"id":1,"type":"resources"}]`)
	h.st.SetSetting("board_layout", `{"w1":{"x":0,"y":0,"w":6,"h":4}}`)
	_, body, _ := h.get("/")
	bi, qi := strings.Index(body, "<b>busy</b>"), strings.Index(body, "<b>quiet</b>")
	if bi < 0 || qi < 0 || bi > qi {
		t.Errorf("the busiest must come first (busy at %d, quiet at %d)", bi, qi)
	}
	if strings.Contains(body, "<b>stopped</b>") {
		t.Error("a stopped container has no usage to show")
	}
	if !strings.Contains(body, `value="80"`) {
		t.Error("no CPU bar")
	}
}
