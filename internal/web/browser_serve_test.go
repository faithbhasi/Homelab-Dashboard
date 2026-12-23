package web

import (
	"context"
	"encoding/base32"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
)

// TestServeForBrowser starts the app with a signed-in session and a slow fake job, writes the address and the
// session cookie to $UPDMON_BROWSER_INFO and keeps running for $UPDMON_BROWSER_SECS seconds, so a real browser can
// look at it (see e2e/browser/livelog.js). It does nothing unless both are set.
func TestServeForBrowser(t *testing.T) {
	info, secs := os.Getenv("UPDMON_BROWSER_INFO"), os.Getenv("UPDMON_BROWSER_SECS")
	if info == "" || secs == "" {
		t.Skip("set UPDMON_BROWSER_INFO and UPDMON_BROWSER_SECS to serve the app for a browser")
	}
	n, _ := strconv.Atoi(secs)
	h := newHarness(t)
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result { // a check takes a moment and finds one update
		time.Sleep(2 * time.Second)
		return checks.Result{Checked: time.Now(), System: kind, Installed: "Docker 29", Pending: []string{"web: newer image"}}
	}
	h.login()
	tid, _ := h.st.CreateTarget("Docker-VM", "docker", map[string]string{"url": "http://proxy"})
	j := &jobs.Job{Name: "Update Docker-VM", Kind: jobs.KindContainer, TargetID: tid, Action: "update", Subject: "web", Label: "apt upgrade on Docker-VM", Trust: jobs.TrustManual,
		State: jobs.Running, When: jobs.When{Mode: jobs.ModeNow}, Params: map[string]string{"commands": "apt-get upgrade -y"}}
	h.st.SaveJob(j)
	var cookie string
	for _, c := range h.c.Jar.Cookies(mustURL(h.ts.URL)) {
		cookie += c.Name + "=" + c.Value + "\n"
	}
	os.WriteFile(info, []byte(h.ts.URL+"\n"+itoa(j.ID)+"\n"+cookie), 0o600)
	go func() { // output arrives slowly, a line every 250 ms, then the job ends; it starts once the browser has the page
		for {
			if _, err := os.Stat(info + ".go"); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		for i := 1; i <= 40; i++ {
			time.Sleep(250 * time.Millisecond)
			h.st.AddLog(j.ID, "out", "Unpacking package-"+strconv.Itoa(i)+" ...")
		}
		j.State = jobs.Done
		h.st.SaveJob(j)
	}()
	time.Sleep(time.Duration(n) * time.Second)
}

// TestServeUpdateDialogForBrowser serves a Docker system with one container update ready and a slow fake
// machine, for e2e/browser/updatedialog.js. Same switches as TestServeForBrowser.
func TestServeUpdateDialogForBrowser(t *testing.T) {
	info, secs := os.Getenv("UPDMON_BROWSER_INFO"), os.Getenv("UPDMON_BROWSER_SECS")
	if info == "" || secs == "" {
		t.Skip("set UPDMON_BROWSER_INFO and UPDMON_BROWSER_SECS to serve the app for a browser")
	}
	n, _ := strconv.Atoi(secs)
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey, "control": "1"})
	e.reply = func(string) string { time.Sleep(700 * time.Millisecond); return "done\n" }
	var cookie string
	for _, c := range e.h.c.Jar.Cookies(mustURL(e.h.ts.URL)) {
		cookie += c.Name + "=" + c.Value + "\n"
	}
	os.WriteFile(info, []byte(e.h.ts.URL+"\n"+itoa(e.id)+"\n"+cookie), 0o600)
	time.Sleep(time.Duration(n) * time.Second)
}

// TestServeSystemsForBrowser serves the Systems page with a host, a VM, an LXC and containers, for
// e2e/browser/systems.js. Same switches as TestServeForBrowser.
func TestServeSystemsForBrowser(t *testing.T) {
	info, secs := os.Getenv("UPDMON_BROWSER_INFO"), os.Getenv("UPDMON_BROWSER_SECS")
	if info == "" || secs == "" {
		t.Skip("set UPDMON_BROWSER_INFO and UPDMON_BROWSER_SECS to serve the app for a browser")
	}
	n, _ := strconv.Atoi(secs)
	h, _ := listHarness(t)
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		if kind == "proxmox" {
			guest := func(id, name, typ, state string, cpu float64, used, size int64) checks.Resource {
				return checks.Resource{Name: name + " (" + id + ")", Type: typ, Status: state, Node: "pve1", CPUPct: cpu, MemUsed: used << 20, MemMax: size << 20, Uptime: 9 * 3600}
			}
			return checks.Result{Checked: time.Now().Add(-5 * time.Minute), System: kind, Installed: "Proxmox VE 9.1", FoundAll: true, Patched: time.Now().Add(-72 * time.Hour),
				Resources: []checks.Resource{{Name: "pve1", Type: "node", Status: "online", CPUPct: 9, MemUsed: 11 << 30, MemMax: 32 << 30},
					guest("101", "docker", "qemu", "running", 4, 2900, 9600), guest("102", "home-assistant", "qemu", "running", 3, 1400, 4096), guest("110", "dns", "lxc", "running", .3, 64, 512), guest("111", "test-box", "lxc", "stopped", 0, 0, 0)},
				Found: []checks.Found{{Kind: "qemu", Key: "101", Name: "docker", State: "running", Addrs: []string{"192.0.2.50"}}, {Kind: "qemu", Key: "102", Name: "home-assistant", State: "running", Addrs: []string{"192.0.2.51"}},
					{Kind: "lxc", Key: "110", Name: "dns", State: "running", Addrs: []string{"192.0.2.53"}}, {Kind: "lxc", Key: "111", Name: "test-box", State: "stopped"}}}
		}
		res := checks.Result{Checked: time.Now().Add(-time.Hour), System: kind, Installed: "Docker 29", FoundAll: true, Pending: []string{"web: newer image behind ghcr.io/x/web:latest"}}
		for n, name := range []string{"web", "db", "plex", "immich", "adguard-home"} {
			c := checks.Resource{Name: name, Type: "container", Status: "running", CPUPct: float64(1 + n*n), MemUsed: int64(100+150*n) << 20, MemMax: 9600 << 20, Uptime: 3 * 86400}
			if name == "db" {
				c = checks.Resource{Name: name, Type: "container", Status: "exited"}
			}
			res.Resources = append(res.Resources, c)
			res.Found = append(res.Found, checks.Found{Kind: "container", Key: name, Name: name, State: c.Status, Image: name + ":latest", Version: "sha256:" + name})
		}
		return res
	}
	// a Proxmox system without a stored token (its credential page offers Rotate) and one finished job (its log opens in a popup)
	if pid, err := h.st.CreateTarget("pve1", "proxmox", map[string]string{"url": "https://pve.invalid:8006"}); err == nil {
		h.st.SaveJob(&jobs.Job{Name: "Update pve1", Kind: jobs.KindOS, TargetID: pid, TargetKind: "host", Action: "update", Label: "Update pve1", State: jobs.Done, Actor: "admin"})
	}
	// a fake Docker socket proxy, so the container rows have their power actions
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			w.WriteHeader(204)
			return
		}
		w.Write([]byte(`[{"Id":"` + ctrID + `","Names":["/web"],"Image":"nginx","ImageID":"sha256:x","State":"running","Status":"Up 2 hours"}]`))
	}))
	defer proxy.Close()
	h.st.UpdateTarget(1, "Docker-VM", map[string]string{"url": proxy.URL, "control": "1", "host_addr": "192.0.2.50"})
	h.post("/scan", url.Values{"csrf": {h.csrf("/systems")}})
	for i := 0; i < 100 && h.srv.Runner.Running(); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	// the Resources widget at the top of the Overview, above the list
	h.st.SetSetting("widgets", `[{"id":1,"type":"resources"},{"id":2,"type":"syslist"}]`)
	h.st.SetSetting("board_layout", `{"w1":{"x":0,"y":0,"w":12,"h":4},"w2":{"x":0,"y":4,"w":12,"h":10}}`)
	h.st.SetSetting("board_v", "2")
	h.st.SetSetting("board_syslist", "1")
	// a day of usage history, so the rows draw their small CPU graph
	for i := 0; i < 48; i++ {
		v := float64(10 + (i*7)%30)
		h.st.AddSamplesEvery(1, time.Now().Add(-time.Duration(48-i)*30*time.Minute), []checks.Resource{
			{Name: "web", Type: "container", CPUPct: v, MemUsed: 100 << 20, MemMax: 512 << 20},
			{Name: "plex", Type: "container", CPUPct: v * 2, MemUsed: 2 << 30, MemMax: 4 << 30}}, 0)
	}
	var cookie string
	for _, c := range h.c.Jar.Cookies(mustURL(h.ts.URL)) {
		cookie += c.Name + "=" + c.Value + "\n"
	}
	os.WriteFile(info, []byte(h.ts.URL+"\n1\n"+cookie), 0o600)
	time.Sleep(time.Duration(n) * time.Second)
}

// TestServeUpdateOpenersForBrowser serves the update dialog world plus a TrueNAS box with an update, so
// every Update button of the Overview, Systems and Automation pages can be pressed, for
// e2e/browser/updateopeners.js. Same switches as TestServeForBrowser.
func TestServeUpdateOpenersForBrowser(t *testing.T) {
	info, secs := os.Getenv("UPDMON_BROWSER_INFO"), os.Getenv("UPDMON_BROWSER_SECS")
	if info == "" || secs == "" {
		t.Skip("set UPDMON_BROWSER_INFO and UPDMON_BROWSER_SECS to serve the app for a browser")
	}
	n, _ := strconv.Atoi(secs)
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey, "control": "1"})
	e.reply = func(string) string { time.Sleep(700 * time.Millisecond); return "done\n" }
	nas, _ := e.h.st.CreateTarget("NAS", "truenas", map[string]string{"host": "10.0.0.2"})
	e.h.st.SaveResult(nas, checks.Result{Checked: time.Now(), Pending: []string{"TrueNAS 24.10.1"}})
	var cookie string
	for _, c := range e.h.c.Jar.Cookies(mustURL(e.h.ts.URL)) {
		cookie += c.Name + "=" + c.Value + "\n"
	}
	os.WriteFile(info, []byte(e.h.ts.URL+"\n"+itoa(e.id)+"\n"+cookie), 0o600)
	time.Sleep(time.Duration(n) * time.Second)
}

// TestServeAppsForBrowser serves the Overview with six apps in two groups, for e2e/browser/logos2.js and
// e2e/browser/rearrange.js. Same switches as TestServeForBrowser.
func TestServeAppsForBrowser(t *testing.T) {
	info, secs := os.Getenv("UPDMON_BROWSER_INFO"), os.Getenv("UPDMON_BROWSER_SECS")
	if info == "" || secs == "" {
		t.Skip("set UPDMON_BROWSER_INFO and UPDMON_BROWSER_SECS to serve the app for a browser")
	}
	n, _ := strconv.Atoi(secs)
	h := newHarness(t)
	h.login()
	tok := h.csrf("/apps")
	for _, a := range [][3]string{{"Plex", "Media", "http://10.0.0.2:32400"}, {"Home Assistant", "Home", "http://10.0.0.3:8123"}, {"Jellyfin", "Media", "http://10.0.0.4:8096"},
		{"Pi-hole", "Home", "http://10.0.0.5/admin"}, {"Grafana", "Home", "http://10.0.0.6:3000"}, {"Nextcloud", "Media", "http://10.0.0.7"}} {
		h.post("/apps", url.Values{"csrf": {tok}, "name_new": {a[0]}, "group_new": {a[1]}, "url_new": {a[2]}})
	}
	// one app with a picture, and one system whose check failed, for e2e/browser/overview2.js
	if lid, err := h.st.AddLogo("pic", "image/png", tinyPNG); err == nil {
		apps := h.srv.loadApps()
		if len(apps) > 0 {
			apps[0].Logo = lid
			h.srv.saveApps(apps)
		}
	}
	// what an older version stored: a raw registry error about Lighthouse's own image and about another one
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		return checks.Result{Checked: time.Now().Add(-time.Hour), System: kind, Installed: "Docker 29",
			Resources: []checks.Resource{{Name: "lighthouse", Type: "container", Status: "running"}, {Name: "private", Type: "container", Status: "running"}},
			Notes: []string{"lighthouse: could not check ghcr.io/faithbhasi/lighthouse:latest: digest: GET https://ghcr.io/token?scope=repository%3Afaithbhasi%2Flighthouse%3Apull&service=ghcr.io: DENIED: requested access to the resource is denied",
				"private: could not check ghcr.io/someone/private:1: digest: GET https://ghcr.io/token?scope=x: DENIED: requested access to the resource is denied"}}
	}
	// a board saved before the merge: three widgets of different heights that stop short of the right edge
	h.st.SetSetting("board_v", "2")
	h.st.SetSetting("board_syslist", "1")
	h.st.SetSetting("widgets", `[{"id":1,"type":"health"},{"id":2,"type":"attention"},{"id":3,"type":"check"},{"id":4,"type":"apps"},{"id":5,"type":"bookmarks"},{"id":6,"type":"history"}]`)
	h.st.SetSetting("board_layout", `{"w1":{"x":0,"y":0,"w":5,"h":2},"w2":{"x":5,"y":0,"w":4,"h":4},"w3":{"x":9,"y":0,"w":2,"h":2},"w4":{"x":0,"y":4,"w":12,"h":3},"w5":{"x":0,"y":7,"w":12,"h":2},"w6":{"x":0,"y":9,"w":12,"h":3}}`)
	h.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"docker"}, "name": {"Docker-VM"}, "url": {"http://docker-proxy:2375"}, "action": {"save"}})
	h.post("/scan", url.Values{"csrf": {tok}})
	for i := 0; i < 100 && h.srv.Runner.Running(); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	var cookie string
	for _, c := range h.c.Jar.Cookies(mustURL(h.ts.URL)) {
		cookie += c.Name + "=" + c.Value + "\n"
	}
	os.WriteFile(info, []byte(h.ts.URL+"\n1\n"+cookie), 0o600)
	time.Sleep(time.Duration(n) * time.Second)
}

// TestServeSecurityForBrowser serves a Docker system whose machine is not confirmed yet and a NAS, for
// e2e/browser/security.js. Creating the file <info>.idle makes the session almost idle. The third line of
// the info file is the authenticator secret. Same switches as TestServeForBrowser.
func TestServeSecurityForBrowser(t *testing.T) {
	info, secs := os.Getenv("UPDMON_BROWSER_INFO"), os.Getenv("UPDMON_BROWSER_SECS")
	if info == "" || secs == "" {
		t.Skip("set UPDMON_BROWSER_INFO and UPDMON_BROWSER_SECS to serve the app for a browser")
	}
	n, _ := strconv.Atoi(secs)
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": hostKeyServer(t)})
	e.h.st.SetSetting(settingSecNotice, "1")
	stub := e.h.srv.Runner.Check
	e.h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		if kind == "docker" && cfg["host_addr"] != "" { // found.js adds a host with its own fake Docker API
			return runner.RunCheck(ctx, kind, cfg, secret)
		}
		return stub(ctx, kind, cfg, secret)
	}
	e.reply = func(cmd string) string { return "0\n" }
	e.h.st.CreateTarget("nas1", "truenas", map[string]string{"host": "10.0.0.2"})
	e.h.post("/login", url.Values{"username": {"admin"}, "password": {"not the password"}})
	var cookie string
	for _, c := range e.h.c.Jar.Cookies(mustURL(e.h.ts.URL)) {
		cookie += c.Name + "=" + c.Value + "\n"
	}
	os.WriteFile(info, []byte(e.h.ts.URL+"\n"+itoa(e.id)+"\n"+base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(e.sec)+"\n"+cookie), 0o600)
	for end := time.Now().Add(time.Duration(n) * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if os.Remove(info+".idle") == nil {
			for _, x := range e.h.st.Sessions() {
				e.h.st.TouchSession(x.ID, time.Now().Add(-29*time.Minute-15*time.Second))
			}
		}
	}
}
