package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// tenContainers is a Docker host whose published ports are real local servers: six are web pages.
func tenContainers(t *testing.T) (proxy *httptest.Server, list *[]string) {
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Content-Type", "text/html") }))
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(404)
	}))
	t.Cleanup(page.Close)
	t.Cleanup(api.Close)
	port := func(s *httptest.Server) string { return mustURL(s.URL).Port() }
	cts := []string{}
	add := func(name, ports string) {
		cts = append(cts, fmt.Sprintf(`{"Id":"id-%s","Names":["/%s"],"Image":"%s:1","ImageID":"i","State":"running","Labels":{"com.docker.compose.project":"media"},"Ports":[%s]}`, name, name, name, ports))
	}
	pub := func(p string) string {
		return `{"IP":"0.0.0.0","PrivatePort":80,"PublicPort":` + p + `,"Type":"tcp"}`
	}
	for i := 1; i <= 6; i++ {
		add(fmt.Sprintf("web%d", i), pub(port(api))+","+pub(port(page))) // two ports: only one is a page
	}
	add("api", pub(port(api)))
	add("db", `{"PrivatePort":5432,"Type":"tcp"}`)
	add("cache", "")
	add("worker", "")
	list = &cts
	proxy = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/containers/json") {
			fmt.Fprint(w, "["+strings.Join(*list, ",")+"]")
			return
		}
		w.WriteHeader(403)
	}))
	t.Cleanup(proxy.Close)
	return proxy, list
}

func dockerForm(csrf, proxy string) url.Values {
	return url.Values{"csrf": {csrf}, "kind": {"docker"}, "name": {"VM"}, "url": {proxy}, "host_addr": {"127.0.0.1"}, "stats": {"0"}, "preview": {"1"}, "action": {"save"}}
}

func appNames(h *harness) string {
	var n []string
	for _, a := range h.srv.loadApps() {
		n = append(n, a.Name)
	}
	return strings.Join(n, ",")
}

func (h *harness) sync(tid int64) {
	h.t.Helper()
	tg, _ := h.st.Target(tid)
	res := runner.RunCheck(context.Background(), tg.Kind, tg.Config, nil)
	if res.Err != nil {
		h.t.Fatal(res.Err)
	}
	h.st.SaveResult(tid, res)
	h.srv.syncItems(context.Background(), tg, res)
}

func TestAddingADockerHost(t *testing.T) {
	h := newHarness(t)
	h.setupAdmin()
	h.srv.Runner.Check = runner.RunCheck
	proxy, list := tenContainers(t)
	f := dockerForm(h.csrf("/systems/new?kind=docker"), proxy.URL)

	code, body, _ := h.post("/systems/new", f)
	if code != 200 || !strings.Contains(body, "Found 10 containers. 6 have a web page.") {
		t.Fatalf("no preview: %d %s", code, body)
	}
	if ts, _ := h.st.Targets(); len(ts) != 0 {
		t.Fatal("nothing may be saved before the owner has seen what was found")
	}
	if n := strings.Count(body, `name="tile"`); n != 6 {
		t.Errorf("%d tick boxes, want one for each web page", n)
	}
	f.Set("picked", "1")
	f["page"] = []string{"media/web1", "media/web2", "media/web3", "media/web4", "media/web5", "media/web6"}
	f["tile"] = f["page"][:5] // web6 is unticked
	if code, body, _ := h.post("/systems/new", f); code != 200 || !strings.Contains(body, "Saved.") {
		t.Fatalf("save: %d %s", code, body)
	}
	for h.srv.Runner.Running() { // the first check, in the background
		time.Sleep(10 * time.Millisecond)
	}
	ts, _ := h.st.Targets()
	tid := ts[0].ID
	its, _ := h.st.Items(tid)
	n := 0
	for _, i := range its {
		if i.Kind == "container" {
			n++
			if i.Group() != "VM" || i.TargetID != tid || i.Name() != i.Key {
				t.Errorf("item %+v", i)
			}
		}
	}
	if n != 10 {
		t.Errorf("%d containers saved, want 10", n)
	}
	if got := appNames(h); got != "web1,web2,web3,web4,web5" {
		t.Fatalf("tiles: %s", got)
	}
	a := h.srv.loadApps()[0]
	if !strings.HasPrefix(a.URL, "http://127.0.0.1:") || a.Group != "VM" || a.System != tid || a.Container != "web1" {
		t.Errorf("tile %+v", a)
	}

	// the owner renames one tile, moves one, and removes one
	apps := h.srv.loadApps()
	apps[0].Name, apps[0].URL, apps[1].Group = "Films", "http://films.example", "Fun"
	h.srv.saveApps(append(apps[:2:2], apps[3:]...))
	h.sync(tid)
	if got := appNames(h); got != "Films,web2,web4,web5" {
		t.Errorf("after a new check: %s", got)
	}
	// recreated containers have new ids, and one is gone
	for i := range *list {
		(*list)[i] = strings.Replace((*list)[i], `"Id":"id-`, `"Id":"new-`, 1)
	}
	*list = append((*list)[:3:3], (*list)[4:]...) // web4
	h.sync(tid)
	apps = h.srv.loadApps()
	if apps[0].URL != "http://films.example" || apps[1].Group != "Fun" || len(apps) != 4 {
		t.Errorf("edits lost: %+v", apps)
	}
	_, body, _ = h.get("/systems")
	if !strings.Contains(body, "Not found") || !strings.Contains(body, "Films") {
		t.Error("the page must show the renamed and the missing container")
	}
	// a container that is new later gets its tile by itself
	*list = append(*list, strings.ReplaceAll((*list)[0], "web1", "web9"))
	h.sync(tid)
	if got := appNames(h); got != "Films,web2,web4,web5,web9" {
		t.Errorf("new container: %s", got)
	}
}

func TestExistingSystemsAreAskedNotGivenTiles(t *testing.T) {
	h := newHarness(t)
	h.setupAdmin()
	proxy, _ := tenContainers(t)
	tid, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": proxy.URL, "host_addr": "127.0.0.1", "stats": "0"})
	h.st.SetSetting("ask_tiles:"+strconv.FormatInt(tid, 10), "1")
	h.srv.saveApps([]App{{ID: 1, Name: "My Web", URL: "http://mine.example", System: tid, Container: "web1", Sub: "mine"}})
	h.sync(tid)
	if got := h.srv.loadApps(); len(got) != 1 || got[0].Name != "My Web" || got[0].URL != "http://mine.example" || got[0].Group != "" || got[0].Sub != "mine" {
		t.Fatalf("the owner's tile was changed: %+v", got)
	}
	_, body, _ := h.get("/systems")
	if !strings.Contains(body, `href="/tiles/choose"`) {
		t.Fatal("no offer on the Systems page")
	}
	_, body, _ = h.get("/tiles/choose")
	if strings.Count(body, `name="tile"`) != 5 {
		t.Fatalf("five pages are left to choose from:\n%s", body)
	}
	var id2 string
	its, _ := h.st.Items(tid)
	v := url.Values{"csrf": {h.csrf("/tiles/choose")}}
	for _, i := range its {
		if strings.HasPrefix(i.Key, "web") && i.Key != "web1" {
			v.Add("page", strconv.FormatInt(i.ID, 10))
		}
		if i.Key == "web2" {
			id2 = strconv.FormatInt(i.ID, 10)
		}
	}
	v.Set("tile", id2)
	h.post("/tiles/choose", v)
	h.sync(tid)
	if got := appNames(h); got != "My Web,web2" {
		t.Errorf("tiles: %s", got)
	}
	if _, body, _ = h.get("/systems"); strings.Contains(body, `href="/tiles/choose"`) {
		t.Error("the offer must go once answered")
	}
}

func TestItemPopup(t *testing.T) {
	h := newHarness(t)
	h.setupAdmin()
	tid, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy:2375"})
	tg, _ := h.st.Target(tid)
	res := checks.Result{FoundAll: true, Found: []checks.Found{{Kind: "container", Key: "hass", Name: "hass", Project: "home", State: "exited"}}}
	h.srv.syncItems(context.Background(), tg, res)
	its, _ := h.st.Items(tid)
	var it store.Item
	for _, i := range its {
		if i.Key == "hass" {
			it = i
		}
	}
	p := "/items/" + strconv.FormatInt(it.ID, 10)
	if _, body, _ := h.get(p); !strings.Contains(body, `value="hass"`) || !strings.Contains(body, `value="VM"`) {
		t.Fatal("the form must open filled in")
	}
	c := h.csrf(p)
	if code, _, _ := h.post(p, url.Values{"csrf": {c}, "name": {"Home"}, "group": {"home"}, "url": {"javascript:alert(1)"}}); code != 400 {
		t.Errorf("a script link was accepted: %d", code)
	}
	h.post(p, url.Values{"csrf": {c}, "name": {"Home"}, "group": {"home"}, "url": {"192.0.2.20:8123"}, "tile": {"1"}})
	if a := h.srv.loadApps(); len(a) != 1 || a[0].Name != "Home" || a[0].URL != "http://192.0.2.20:8123" {
		t.Fatalf("tile: %+v", a)
	}
	if _, body, _ := h.get(p); !strings.Contains(body, "Use detected value") {
		t.Error("an edited value offers the detected one")
	}
	h.post(p, url.Values{"csrf": {c}, "reset": {"name"}})
	if a := h.srv.loadApps(); a[0].Name != "hass" || a[0].URL != "http://192.0.2.20:8123" {
		t.Errorf("reset: %+v", a)
	}
	if h.post(p, url.Values{"csrf": {c}, "act": {"remove"}}); len(h.srv.loadApps()) != 1 {
		t.Error("a container that is there cannot be removed from the list")
	}
	res.Found = nil
	h.srv.syncItems(context.Background(), tg, res)
	h.post(p, url.Values{"csrf": {c}, "act": {"remove"}})
	if _, err := h.st.Item(it.ID); err == nil || len(h.srv.loadApps()) != 0 {
		t.Error("Remove must forget the item and its tile")
	}
}

func TestHostsGetATileFromTheirOwnAddress(t *testing.T) {
	h := newHarness(t)
	for kind, cfg := range map[string]map[string]string{
		"proxmox": {"url": "https://192.0.2.10:8006"}, "truenas": {"host": "192.0.2.30"}, "homeassistant": {"url": "http://192.0.2.40:8123"},
		"linux": {"addr": "127.0.0.1:1"},
	} {
		id, _ := h.st.CreateTarget(kind, kind, cfg)
		tg, _ := h.st.Target(id)
		h.srv.syncItems(context.Background(), tg, checks.Result{})
	}
	got := map[string]string{}
	for _, a := range h.srv.loadApps() {
		got[a.Name] = a.URL
	}
	if len(got) != 3 || got["proxmox"] != "https://192.0.2.10:8006" || got["truenas"] != "https://192.0.2.30" || got["homeassistant"] != "http://192.0.2.40:8123" {
		t.Errorf("tiles: %v", got)
	}
}

func TestEditingASystemKeepsWhatOtherPagesStored(t *testing.T) {
	h := newHarness(t)
	h.setupAdmin()
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy:2375", "patch_addr": "192.0.2.20", "patch_host_key": "k", "mode": "manual"})
	p := "/systems/" + strconv.FormatInt(id, 10)
	h.post(p, url.Values{"csrf": {h.csrf(p)}, "name": {"VM2"}, "url": {"http://proxy:2375"}, "group": {"Rack"}})
	tg, _ := h.st.Target(id)
	if tg.Name != "VM2" || tg.Config["group"] != "Rack" || tg.Config["patch_addr"] != "192.0.2.20" || tg.Config["patch_host_key"] != "k" || tg.Config["mode"] != "manual" {
		t.Errorf("lost on edit: %+v", tg)
	}
}

// Containers start in a group named after their Docker host, and a group the owner typed stays.
func TestContainersAreGroupedByTheirDockerHost(t *testing.T) {
	h := newHarness(t)
	h.setupAdmin()
	proxy, _ := tenContainers(t)
	tid, _ := h.st.CreateTarget("Docker-VM", "docker", map[string]string{"url": proxy.URL, "host_addr": "127.0.0.1", "stats": "0"})
	groups := func() (n int, typed string) {
		h.sync(tid)
		its, _ := h.st.Items(tid)
		for _, i := range its {
			if i.Kind != "container" {
				continue
			}
			if i.Group() == "Docker-VM" {
				n++
			}
			if i.Key == "web1" {
				typed = i.Group()
			}
			if i.Project != "media" {
				t.Errorf("%s lost its compose project: %q", i.Key, i.Project)
			}
		}
		return
	}
	if n, _ := groups(); n != 10 {
		t.Fatalf("%d of 10 containers are in the group of their host", n)
	}
	for _, a := range h.srv.loadApps() {
		if a.Group != "Docker-VM" {
			t.Errorf("tile %s is in %q", a.Name, a.Group)
		}
	}
	its, _ := h.st.Items(tid)
	for _, i := range its {
		if i.Key == "web1" {
			h.st.EditItem(i.ID, map[string]string{"group": "Fun"})
		}
	}
	if n, typed := groups(); n != 9 || typed != "Fun" {
		t.Errorf("after typing a group: %d with the host, web1 in %q", n, typed)
	}
}
