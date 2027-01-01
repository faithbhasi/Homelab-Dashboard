package web

import (
	"context"
	"encoding/base32"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/jobs"
	"github.com/faithbhasi/lighthouse/internal/runner"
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
	e.reply = func(cmd string) string { time.Sleep(700 * time.Millisecond); return cmd + "\n== done\n" }
	e.h.st.SaveResult(e.id, checks.Result{Checked: time.Now(), Pending: []string{"web: newer image"}, FoundAll: true,
		Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}, {Name: "db", Type: "container", Status: "running"}}})
	e.h.st.SaveScript(0, "Clean logs", "journalctl --vacuum-time=14d")
	e.h.st.SetPatchEnabled(e.id, true)
	e.h.askFor()
	var cookie string
	for _, c := range e.h.c.Jar.Cookies(mustURL(e.h.ts.URL)) {
		cookie += c.Name + "=" + c.Value + "\n"
	}
	// eight updates confirmed together, more than a browser has connections for; they run once the browser has the page
	var many []*jobs.Job
	for i := 1; i <= 8; i++ {
		j := &jobs.Job{Name: "Update app-" + strconv.Itoa(i), Kind: jobs.KindContainer, TargetID: e.id, Action: "update", Subject: "app", Label: "Update app", Trust: jobs.TrustManual,
			State: jobs.Armed, Batch: "eight", When: jobs.When{Mode: jobs.ModeNow}, Params: map[string]string{}}
		e.h.st.SaveJob(j)
		many = append(many, j)
	}
	go func() {
		for {
			if _, err := os.Stat(info + ".go"); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		for _, j := range many {
			j.State = jobs.Running
			e.h.st.SaveJob(j)
			e.h.st.AddLog(j.ID, "out", "Pulling "+j.Name)
			time.Sleep(400 * time.Millisecond)
			j.State, j.LastOK = jobs.Done, true
			e.h.st.SaveJob(j)
		}
	}()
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
	h.st.AuditAt(time.Now().Add(-26*time.Hour), "x", "job-done", "Update container web on Docker-VM: done")
	h.st.AuditAt(time.Now().Add(-7*24*time.Hour), "x", "job-failed", "Scheduled update of container immich on Docker-VM: pull failed: write /var/lib/docker/tmp/GetImageBlob: no space left on device. Free some space on the machine and try again")
	for i, n := range []int{0, 3, 1, 0, 5, 2, 0, 1, 0, 0, 7, 1, 0} { // for the graph: n updates, i days ago
		for k := range n {
			h.st.AuditAt(time.Now().Add(-time.Duration(i*24+1)*time.Hour), "x", []string{"job-done", "job-done", "job-failed"}[k%3], "Update container app"+strconv.Itoa(k)+" on Docker-VM: no answer")
		}
	}
	h.st.AuditAt(time.Now().Add(-8*24*time.Hour), "x", "job-rolled-back", "Automatic update of container plex on Docker-VM")
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		if kind == "proxmox" {
			guest := func(id, name, typ, state string, cpu float64, used, size int64) checks.Resource {
				up := int64(9 * 3600)
				if state == "stopped" {
					up = 0
				}
				return checks.Resource{Name: name + " (" + id + ")", Type: typ, Status: state, Node: "pve1", CPUPct: cpu, MemUsed: used << 20, MemMax: size << 20, Uptime: up}
			}
			return checks.Result{Checked: time.Now().Add(-5 * time.Minute), System: kind, Installed: "Proxmox VE 9.1", FoundAll: true, Patched: time.Now().Add(-72 * time.Hour),
				Resources: []checks.Resource{{Name: "pve1", Type: "node", Status: "online", CPUPct: 9, MemUsed: 11 << 30, MemMax: 32 << 30, Uptime: 112 * 86400},
					guest("101", "docker", "qemu", "running", 4, 2900, 9600), guest("102", "home-assistant", "qemu", "running", 3, 1400, 4096), guest("110", "dns", "lxc", "running", .3, 64, 512), guest("111", "test-box", "lxc", "stopped", 0, 0, 0)},
				Found: []checks.Found{{Kind: "qemu", Key: "101", Name: "docker", State: "running", Addrs: []string{"192.0.2.50"}}, {Kind: "qemu", Key: "102", Name: "home-assistant", State: "running", Addrs: []string{"192.0.2.51"}},
					{Kind: "lxc", Key: "110", Name: "dns", State: "running", Addrs: []string{"192.0.2.53"}}, {Kind: "lxc", Key: "111", Name: "test-box", State: "stopped"}}}
		}
		res := checks.Result{Checked: time.Now().Add(-time.Hour), System: kind, Installed: "Docker 29", FoundAll: true, Pending: []string{"web: newer image behind ghcr.io/x/web:latest"}}
		for n, name := range []string{"web", "db", "plex", "immich", "adguard-home"} {
			c := checks.Resource{Name: name, Type: "container", Status: "running", CPUPct: float64(1 + n*n), MemUsed: int64(100+150*n) << 20, MemMax: 9600 << 20, DiskUsed: int64(180+400*n) << 20, DiskMax: 98 << 30, HostDisk: 41 << 30, Uptime: 3 * 86400}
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
	// a fake Docker socket proxy, so the container rows have their power actions; db is stopped until it is started
	dbID := strings.Repeat("d", 64)
	var dbState atomic.Value
	dbState.Store("exited")
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			if strings.HasSuffix(r.URL.Path, dbID+"/start") {
				dbState.Store("running")
			}
			w.WriteHeader(204)
			return
		}
		w.Write([]byte(`[{"Id":"` + ctrID + `","Names":["/web"],"Image":"nginx","ImageID":"sha256:x","State":"running","Status":"Up 2 hours"},{"Id":"` + dbID + `","Names":["/db"],"Image":"db","ImageID":"sha256:y","State":"` + dbState.Load().(string) + `"}]`))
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
	e.h.st.SaveResult(e.id, checks.Result{Checked: time.Now(), Pending: []string{"web: newer image"}, FoundAll: true,
		Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}}})
	var cookie string
	for _, c := range e.h.c.Jar.Cookies(mustURL(e.h.ts.URL)) {
		cookie += c.Name + "=" + c.Value + "\n"
	}
	os.WriteFile(info, []byte(e.h.ts.URL+"\n"+itoa(e.id)+"\n"+cookie), 0o600)
	time.Sleep(time.Duration(n) * time.Second)
}

// TestServeOverviewForBrowser serves an Overview with everything on it (four hosts, ten containers, apps in two groups,
// a week of history, a scheduled job), for e2e/browser/overview.js and logos.js. Same switches as TestServeForBrowser.
func TestServeOverviewForBrowser(t *testing.T) {
	info, secs := os.Getenv("UPDMON_BROWSER_INFO"), os.Getenv("UPDMON_BROWSER_SECS")
	if info == "" || secs == "" {
		t.Skip("set UPDMON_BROWSER_INFO and UPDMON_BROWSER_SECS to serve the app for a browser")
	}
	n, _ := strconv.Atoi(secs)
	h := newHarness(t)
	h.login()
	pve, _ := h.st.CreateTarget("pve", "proxmox", map[string]string{"url": "https://192.0.2.10:8006"})
	docker, _ := h.st.CreateTarget("Docker-VM", "docker", map[string]string{"url": "http://proxy:2375", "host_addr": "192.0.2.50"})
	ha, _ := h.st.CreateTarget("Home Assistant", "homeassistant", map[string]string{"url": "http://192.0.2.51:8123"})
	nas, _ := h.st.CreateTarget("TrueNAS", "truenas", map[string]string{"host": "192.0.2.52"})
	names := []string{"AdGuard Home", "Homer", "Immich", "Nginx Proxy", "Paperless", "Plex", "Portainer", "Uptime Kuma", "Vaultwarden", "Watchtower"}
	var slow atomic.Bool
	h.srv.Runner.Check = func(_ context.Context, kind string, cfg map[string]string, _ []byte) checks.Result {
		if slow.Load() {
			time.Sleep(1500 * time.Millisecond)
		}
		r := checks.Result{Checked: time.Now().Add(-5 * time.Minute), System: kind, FoundAll: true, Patched: time.Now().Add(-26 * time.Hour)}
		if slow.Load() {
			r.Checked = time.Now()
		}
		switch kind {
		case "proxmox":
			r.Resources = []checks.Resource{{Name: "pve", Type: "node", Status: "online", CPUPct: 9, MemUsed: 11 << 30, MemMax: 32 << 30, Uptime: 112 * 86400}}
		case "docker":
			r.Pending = []string{"Immich: newer image behind immich:release", "Plex: newer image behind plex:latest"}
			r.Notes = []string{"Homer: could not check ghcr.io/x/homer:latest: digest: GET https://ghcr.io/token?scope=repository%3Ax%2Fhomer%3Apull: DENIED: requested access to the resource is denied"}
			for i, name := range names {
				c := checks.Resource{Name: name, Type: "container", Status: "running", CPUPct: float64(1 + i), MemUsed: int64(90+40*i) << 20, MemMax: 10 << 30, DiskUsed: int64(180+400*i) << 20, DiskMax: 98 << 30, HostDisk: 41 << 30}
				if name == "Uptime Kuma" {
					c = checks.Resource{Name: name, Type: "container", Status: "exited"}
				}
				r.Resources = append(r.Resources, c)
				r.Found = append(r.Found, checks.Found{Kind: "container", Key: name, Name: name, State: c.Status, Version: "sha256:" + name})
			}
		case "truenas":
			r.Pending = []string{"TrueNAS 25.10.2"}
		}
		return r
	}
	h.scan()
	for d := 0; d < 7; d++ {
		for i, id := range []int64{pve, docker, ha, nas} {
			r := checks.Result{Checked: time.Now()}
			if i == 1 && d < 3 {
				r.Pending = []string{"x"}
			}
			if i == 3 && d == 4 {
				r.Err = errors.New("did not answer")
			}
			h.st.AddHistory(time.Now().AddDate(0, 0, -d).Format("2006-01-02"), id, r)
		}
	}
	next := time.Now().AddDate(0, 0, 4)
	h.st.SaveJob(&jobs.Job{Name: "Update Docker-VM", Kind: jobs.KindDocker, TargetID: docker, State: jobs.Armed, When: jobs.When{Mode: jobs.ModeWindow}, Next: time.Date(next.Year(), next.Month(), next.Day(), 3, 0, 0, 0, time.Local)})
	apps := []App{{Name: "AdGuard Home", Container: "AdGuard Home"}, {Name: "Home Assistant", System: ha}, {Name: "Homer", Container: "Homer"}, {Name: "Immich", Container: "Immich"}, {Name: "Nginx Proxy", Container: "Nginx Proxy"},
		{Name: "Plex", Container: "Plex"}, {Name: "TrueNAS", System: nas}, {Name: "Vaultwarden", Container: "Vaultwarden"}, {Name: "Proxmox docs", Group: "Docs"}, {Name: "Homelab wiki", Group: "Docs"}}
	for i := range apps {
		apps[i].ID, apps[i].URL = i+1, "http://192.0.2.50:"+strconv.Itoa(8001+i)
		if apps[i].Container != "" {
			apps[i].System = docker
		}
	}
	h.srv.saveApps(apps)
	slow.Store(true)
	var cookie string
	for _, c := range h.c.Jar.Cookies(mustURL(h.ts.URL)) {
		cookie += c.Name + "=" + c.Value + "\n"
	}
	os.WriteFile(info, []byte(h.ts.URL+"\n"+itoa(docker)+"\n"+cookie), 0o600)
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
