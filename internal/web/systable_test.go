package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

var rowRe = regexp.MustCompile(`(?s)<tr class="([^"]*\bd\d[^"]*)" data-depth="(\d)".*?<b class="nmt">([^<]*)</b>`)

// tree reads the table back as "depth name" lines.
func tree(body string) string {
	var out []string
	for _, m := range rowRe.FindAllStringSubmatch(body, -1) {
		out = append(out, m[2]+" "+m[3])
	}
	return strings.Join(out, "\n")
}

// homelab is a Proxmox host with a VM and an LXC, and a Docker host that has the VM's address.
func homelab(t *testing.T) (h *harness, pve, docker int64) {
	h = newHarness(t)
	h.login()
	pve, _ = h.st.CreateTarget("pve", "proxmox", map[string]string{"url": "https://192.0.2.10:8006", "node": "pve"})
	docker, _ = h.st.CreateTarget("Docker-VM", "docker", map[string]string{"url": "http://proxy:2375", "host_addr": "192.0.2.50"})
	h.srv.Runner.Check = func(_ context.Context, kind string, _ map[string]string, _ []byte) checks.Result {
		if kind == "proxmox" {
			res := []checks.Resource{{Name: "pve", Type: "node", Status: "online", CPUPct: 9, MemUsed: 11 << 30, MemMax: 32 << 30},
				{Name: "docker (101)", Type: "qemu", Status: "running", Node: "pve", CPUPct: 4}, {Name: "dns (102)", Type: "lxc", Status: "stopped", Node: "pve"}}
			return checks.Result{Checked: time.Now(), Resources: res, FoundAll: true, Found: []checks.Found{
				{Kind: "qemu", Key: "101", Name: "docker", State: "running", Addrs: []string{"192.0.2.50"}}, {Kind: "lxc", Key: "102", Name: "dns", State: "stopped"}}}
		}
		return checks.Result{Checked: time.Now(), Installed: "Docker 29", Pending: []string{"immich: newer image behind immich:1"}, Notes: []string{"db: could not check db:1: DENIED"},
			Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running", CPUPct: 2, MemUsed: 1 << 30, MemMax: 8 << 30}, {Name: "immich", Type: "container", Status: "running", CPUPct: 5}, {Name: "db", Type: "container", Status: "exited", Failed: "exited with code 1"}},
			FoundAll:  true, Found: []checks.Found{{Kind: "container", Key: "web", Name: "web", Version: "sha256:1"}, {Kind: "container", Key: "immich", Name: "immich"}, {Kind: "container", Key: "db", Name: "db"}}}
	}
	h.scan()
	return h, pve, docker
}

func (h *harness) scan() {
	h.post("/scan", url.Values{"csrf": {h.csrf("/systems")}})
	for i := 0; i < 200 && h.srv.Runner.Running(); i++ {
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSystemsAreATreeAndTheMachineIsConfirmed(t *testing.T) {
	h, _, docker := homelab(t)
	_, body, _ := h.get("/systems")
	if got := tree(body); got != "0 Docker-VM\n1 db\n1 immich\n1 web\n0 pve\n1 dns (102)\n1 docker (101)" {
		t.Fatalf("before it is confirmed:\n%s", got)
	}
	post := "/systems/" + itoa(docker) + "/runs-on"
	if !strings.Contains(body, `action="`+post+`"`) || !strings.Contains(body, "192.0.2.50") {
		t.Fatal("the VM with the same address must be suggested")
	}
	its, _ := h.st.Items(0)
	var vm, web store.Item
	for _, i := range its {
		switch i.Key {
		case "101":
			vm = i
		case "web":
			web = i
		}
	}
	tok := h.csrf("/systems")
	if c, _, _ := h.post(post, url.Values{"csrf": {tok}, "item": {itoa(web.ID)}}); c != 400 {
		t.Errorf("a container is not a machine: %d", c)
	}
	if c, _, _ := h.post(post, url.Values{"csrf": {tok}, "item": {itoa(vm.ID)}}); c != 303 {
		t.Fatalf("confirm: %d", c)
	}
	_, body, _ = h.get("/systems")
	if got := tree(body); got != "0 pve\n1 dns (102)\n1 docker (101)\n2 Docker-VM\n3 db\n3 immich\n3 web" {
		t.Errorf("confirmed:\n%s", got)
	}
	if strings.Contains(body, `action="`+post+`"`) {
		t.Error("an answered suggestion does not come back")
	}
	// a filter keeps the machines a match runs on, so its place in the tree stays clear
	_, body, _ = h.get("/systems?state=stopped&type=container")
	if got := tree(body); got != "0 pve\n1 docker (101)\n2 Docker-VM\n3 db" {
		t.Errorf("filtered:\n%s", got)
	}
	h.post(post, url.Values{"csrf": {tok}, "item": {"no"}})
	_, body, _ = h.get("/systems")
	if !strings.HasPrefix(tree(body), "0 Docker-VM") || strings.Contains(body, `action="`+post+`"`) {
		t.Error("no means its own machine, without asking again")
	}
}

func TestSystemsColumnsAndWords(t *testing.T) {
	h, _, docker := homelab(t)
	_, body, _ := h.get("/systems")
	i := 0
	for _, c := range []string{"Name", "Status", "Host", "CPU", "RAM", "Disk", "Updates", "Last checked", "Last patched"} {
		j := strings.Index(body[i:], ">"+c+"<")
		if j < 0 {
			t.Fatalf("column %s missing or out of order", c)
		}
		i += j
	}
	for _, want := range []string{"Running", "Stopped", "Failed", "1 available", "Up to date", "Could not check", "Unknown", `11.0 GB (34%) <small class="of">of 32.0 GB</small>`, `/updates/start?sel=` + itoa(docker) + `%3ac%3aimmich`} {
		if !strings.Contains(body, want) {
			t.Errorf("the table lacks %q", want)
		}
	}
	for _, gone := range []string{`type="search" name="q" value`, "Saved views", "Details of", "Compact", ">Apply<"} {
		if strings.Contains(body, gone) {
			t.Errorf("%q must be gone", gone)
		}
	}
	// a running container with an update waiting is orange, one that failed is red, one that is off is grey
	for name, dot := range map[string]string{"immich": "warn", "db": "bad", "web": "ok", `dns \(102\)`: "off"} {
		if !regexp.MustCompile(`(?s)<b class="nmt">` + name + `</b>.{0,400}?<span class="dot ` + dot + `">`).MatchString(body) {
			t.Errorf("%s should have the dot %s", name, dot)
		}
	}
}

func TestSystemsSortIsRememberedAndFiltersCanBeCleared(t *testing.T) {
	h, _, _ := homelab(t)
	_, body, _ := h.get("/systems?sort=cpu&dir=desc")
	if got := tree(body); got != "0 pve\n1 docker (101)\n1 dns (102)\n0 Docker-VM\n1 immich\n1 web\n1 db" {
		t.Errorf("by CPU, without a number last:\n%s", got)
	}
	if !strings.Contains(body, `aria-sort="descending"`) {
		t.Error("the sorted column must say so")
	}
	if _, again, _ := h.get("/systems"); tree(again) != tree(body) {
		t.Errorf("the last sort must be remembered:\n%s", tree(again))
	}
	_, body, _ = h.get("/systems?updates=failed")
	if !strings.Contains(body, `class="on"`) || !strings.Contains(body, ">Clear<") {
		t.Error("a filtered column is highlighted and can be cleared")
	}
	if got := tree(body); got != "0 Docker-VM\n1 db" {
		t.Errorf("updates=failed:\n%s", got)
	}
	if v := parseSysView(httptest.NewRequest("GET", "/systems?sort=bogus&dir=x&state=y&type=z&updates=q", nil), ""); v != (sysView{Sort: "name"}) {
		t.Errorf("unknown values are ignored: %+v", v)
	}
	h.srv.Runner.Check = nil
	_, body, _ = h.get("/systems?host=nowhere")
	if !strings.Contains(body, "Nothing matches") {
		t.Error("an empty result must say so and offer a way out")
	}
}

func TestLastPatchedShowsWhereItComesFrom(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		job  time.Time
		det  store.ItemInfo
		want time.Time
		by   string
	}{
		{by: "Lighthouse has not seen an update"},
		{job: now, want: now, by: "updated from Lighthouse"},
		{det: store.ItemInfo{Patched: now.Unix(), PatchedBy: "seen by a check"}, want: now, by: "seen by a check"},
		// the check right after an update from Lighthouse notices the same change
		{job: now.Add(-2 * time.Minute), det: store.ItemInfo{Patched: now.Unix(), PatchedBy: "seen by a check"}, want: now.Add(-2 * time.Minute), by: "updated from Lighthouse"},
		{job: now.Add(-48 * time.Hour), det: store.ItemInfo{Patched: now.Unix(), PatchedBy: "from the history"}, want: now, by: "from the history"},
	} {
		got, by := lastPatched(c.job, c.det)
		if got.Unix() != c.want.Unix() || !strings.Contains(by, c.by) {
			t.Errorf("%+v: %v %q", c, got, by)
		}
	}
	h, _, docker := homelab(t)
	h.srv.Runner.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		return checks.Result{Checked: time.Now(), Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}}, Found: []checks.Found{{Kind: "container", Key: "web", Name: "web", Version: "sha256:2"}}}
	}
	h.scan()
	if _, body, _ := h.get("/systems/" + itoa(docker) + "/details?sel=" + itoa(docker) + "%3Ac%3Aweb"); !strings.Contains(body, "Last patched") || !strings.Contains(body, "seen by a check") {
		t.Error("the details must say when it was patched and how that is known")
	}
}

func TestRowMenuAndDetails(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"Id":"` + ctrID + `","Names":["/web"],"Image":"nginx","State":"running"}]`))
	}))
	defer proxy.Close()
	h, _, docker := homelab(t)
	id := itoa(docker)
	h.st.UpdateTarget(docker, "Docker-VM", map[string]string{"url": proxy.URL, "control": "1"})
	_, body, _ := h.get("/systems")
	for _, want := range []string{`href="/systems/` + id + `/delete"`, `href="/systems/` + id + `/power/reboot"`, `href="/containers/` + id + "/" + ctrID + `/restart?n=web"`, `href="/systems/` + id + `/details?sel=` + id + `%3ac%3aweb"`} {
		if !strings.Contains(body, want) {
			t.Errorf("row menu lacks %s", want)
		}
	}
	if c, b, _ := h.get("/systems/" + id + "/delete"); c != 200 || !strings.Contains(b, "Remove Docker-VM?") {
		t.Errorf("Remove asks first: %d", c)
	}
	if ts, _ := h.st.Targets(); len(ts) != 2 {
		t.Fatal("opening the question must not remove anything")
	}
	if c, b, _ := h.get("/systems/" + id + "/details?sel=" + id); c != 200 || !strings.Contains(b, "Check now") || !strings.Contains(b, `name="item"`) {
		t.Errorf("host details: %d", c)
	}
	if c, _, _ := h.get("/systems/" + id + "/details?sel=999:c:nope"); c != 404 {
		t.Errorf("unknown row: %d", c)
	}
	// the machine a removed system was on is forgotten: its id can be used again
	h.st.SetSetting("runs_on:"+id, "no")
	h.st.DeleteTarget(docker)
	if h.st.Setting("runs_on:"+id, "") != "" {
		t.Error("a removed system keeps its answer")
	}
}

func TestAddIsATwoLevelMenu(t *testing.T) {
	h := newHarness(t)
	h.login()
	_, body, _ := h.get("/systems")
	_, menu, ok := strings.Cut(body, `id="addsys"`)
	if !ok {
		t.Fatal("no Add menu")
	}
	for first, kinds := range map[string][]string{"host": {"proxmox", "truenas", "homeassistant", "linux"}, "vm": {"homeassistant", "linux"}, "lxc": {"linux"}, "containers": {"docker"}} {
		_, sub, ok := strings.Cut(menu, `id="add-`+first+`"`)
		if !ok || !strings.Contains(menu, `popovertarget="add-`+first+`"`) {
			t.Fatalf("no second level for %s", first)
		}
		sub, _, _ = strings.Cut(sub, "</div>")
		for _, k := range kinds {
			if !strings.Contains(sub, "/systems/new?kind="+k) {
				t.Errorf("%s lacks %s", first, k)
			}
		}
		if n := strings.Count(sub, "/systems/new?kind="); n != len(kinds) {
			t.Errorf("%s offers %d kinds, want %d", first, n, len(kinds))
		}
	}
}

func TestOverviewTableSortsButDoesNotFilterOrAct(t *testing.T) {
	h, _, _ := homelab(t)
	_, body, _ := h.get("/?sl_state=stopped")
	_, body, _ = strings.Cut(body, `class="systbl`)
	if got := tree(body); !strings.HasPrefix(got, "0 immich") || strings.Count(got, "\n") != 6 {
		t.Errorf("every system, what needs attention first:\n%s", got)
	}
	if !strings.Contains(body, "sl_sort=name") || strings.Contains(body, `class="hm"`) || strings.Contains(body, "⋯") {
		t.Error("the Overview sorts, but has no filters and no actions")
	}
}

// Each container row has one button beside the ⋯ menu: Stop while it runs, Start while it does not. Lighthouse
// and the proxy it reads Docker through offer neither Stop nor Restart, because the server refuses both.
func TestRowsHaveAStartOrStopButton(t *testing.T) {
	ids := map[string]string{}
	var list []string
	for i, c := range []string{"web running", "db exited", "lighthouse running", "docker-proxy running"} {
		name, state, _ := strings.Cut(c, " ")
		ids[name] = strings.Repeat(strconv.Itoa(i+1), 64)
		list = append(list, `{"Id":"`+ids[name]+`","Names":["/`+name+`"],"Image":"x","State":"`+state+`"}`)
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("[" + strings.Join(list, ",") + "]")) }))
	defer proxy.Close()
	h, _, docker := homelab(t)
	h.srv.Runner.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		r := checks.Result{Checked: time.Now()}
		for name := range ids {
			r.Resources = append(r.Resources, checks.Resource{Name: name, Type: "container", Status: "running"})
		}
		return r
	}
	h.scan()
	page := func(control string) string {
		h.st.UpdateTarget(docker, "Docker-VM", map[string]string{"url": proxy.URL, "control": control})
		_, body, _ := h.get("/systems")
		return body
	}
	body := page("1")
	link := func(name, act string) string {
		return "/containers/" + itoa(docker) + "/" + ids[name] + "/" + act + "?n=" + name
	}
	for name, act := range map[string]string{"web": "stop", "db": "start"} {
		if !strings.Contains(body, `<a class="btn secondary sm pow p`+act+`" href="`+link(name, act)+`"`) {
			t.Errorf("%s has no %s button", name, act)
		}
	}
	if n := strings.Count(body, `sm pow p`); n != 2 {
		t.Errorf("%d buttons, want 2", n)
	}
	for _, name := range []string{"lighthouse", "docker-proxy"} {
		if strings.Contains(body, link(name, "stop")) || strings.Contains(body, link(name, "restart")) {
			t.Errorf("%s offers what the server refuses", name)
		}
	}
	if strings.Contains(page("0"), `sm pow p`) {
		t.Error("a button although start and stop is switched off")
	}
}

func TestTheTableShowsAndSortsByUptime(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://192.0.2.9:2375"})
	h.st.SaveResult(id, checks.Result{Checked: time.Now(), Resources: []checks.Resource{{Name: "old", Type: "container", Status: "running", Uptime: 35 * 86400}, {Name: "new", Type: "container", Status: "running", Uptime: 300}, {Name: "mid", Type: "container", Status: "running", Uptime: 30 * 3600}, {Name: "off", Type: "container", Status: "exited"}}})
	_, body, _ := h.get("/systems?sort=uptime&dir=desc")
	if got := tree(body); got != "0 VM\n1 old\n1 mid\n1 new\n1 off" {
		t.Errorf("longest first, stopped last:\n%s", got)
	}
	has(t, body, `<td class="c-up n">35 days</td>`, `<td class="c-up n">30 h</td>`, `<td class="c-up n">5 min</td>`, `<td class="c-up n"></td>`)
}
