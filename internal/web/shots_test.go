package web

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

// TestRenderPagesForScreenshots writes every main page as a static HTML file so the layout can be
// checked in a real browser. It does nothing unless UPDMON_SHOTS_DIR is set.
//
//	UPDMON_SHOTS_DIR=/tmp/shots go test ./internal/web -run Screenshots
func TestRenderPagesForScreenshots(t *testing.T) {
	dir := os.Getenv("UPDMON_SHOTS_DIR")
	if dir == "" {
		t.Skip("set UPDMON_SHOTS_DIR to render pages")
	}
	h := newHarness(t)
	tok := h.signedIn()
	GB := int64(1 << 30)
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		switch kind {
		case "docker":
			return checks.Result{Checked: time.Now().Add(-90 * time.Minute), System: kind, Installed: "Docker 29.10.2", Notes: []string{
				"docker live-restore: disabled",
				"meettunes: could not check meettunes:latest: registry returned UNAUTHORIZED",
				"major version available: postgres 17 (running 14)"},
				Pending: []string{"immich_server: sha256:4f1c9e0b2d8a7c6e5b3a1f09d8c7b6a5e4d3c2b1a0f9e8d7c6b5a4f3e2d1c0b9 -> sha256:aa11bb22cc33dd44ee55ff6600778899aabbccddeeff00112233445566778899"},
				Resources: []checks.Resource{
					{Name: "adguard", Type: "container", Status: "running", CPUPct: 2, MemUsed: 80 << 20, MemMax: 512 << 20, Detail: "adguard/adguardhome:latest"},
					{Name: "immich_server", Type: "container", Status: "running", CPUPct: 41, MemUsed: 1800 << 20, MemMax: 2 * GB, Detail: "ghcr.io/immich-app/immich-server@sha256:4f1c9e0b2d8a7c6e5b3a1f09d8c7b6a5e4d3c2b1a0f9e8d7c6b5a4f3e2d1c0b9"},
					{Name: "updmon", Type: "container", Status: "running", MemUsed: 22 << 20, MemMax: 100 << 20, Detail: "updmon:local"},
					{Name: "firefox", Type: "container", Status: "exited", Detail: "jlesage/firefox:latest"},
				}}
		case "proxmox":
			return checks.Result{Checked: time.Now().Add(-90 * time.Minute), System: kind, Installed: "8.4.1", Available: "8.4.5", Pending: []string{"pve-manager 8.4.1 -> 8.4.5", "pve-kernel 6.8.12-9 -> 6.8.12-11"}, Notes: []string{"new kernel pending: reboot needed after upgrade"},
				Resources: []checks.Resource{
					{Name: "pve1", Type: "node", Status: "online", CPUPct: 12, MemUsed: 20 * GB, MemMax: 64 * GB, DiskUsed: 200 * GB, DiskMax: 900 * GB, Uptime: 86400 * 40},
					{Name: "docker-vm", Type: "qemu", Status: "running", CPUPct: 33, MemUsed: 6 * GB, MemMax: 8 * GB, DiskUsed: 40 * GB, DiskMax: 100 * GB, Uptime: 86400 * 9},
					{Name: "tailscale", Type: "lxc", Status: "stopped", DiskMax: 8 * GB}}}
		case "truenas":
			return checks.Result{Checked: time.Now().Add(-90 * time.Minute), System: kind, Err: fmt.Errorf("connecting to 10.0.0.2:443: connect: connection refused")}
		}
		return checks.Result{Checked: time.Now().Add(-90 * time.Minute), System: kind, Installed: "2026.12", Pending: nil}
	}
	add := func(kind, name, group string, cfg url.Values) {
		cfg.Set("csrf", tok)
		cfg.Set("kind", kind)
		cfg.Set("name", name)
		cfg.Set("group", group)
		cfg.Set("action", "save")
		h.post("/systems/new", cfg)
	}
	add("docker", "Docker-VM", "Rack", url.Values{"url": {"http://docker-proxy:2375"}})
	add("proxmox", "Proxmox", "Rack", url.Values{"url": {"https://10.0.0.5:8006"}, "node": {"pve1"}, "token_id": {"updmon@pve!monitor"}, "secret": {strings.Repeat("a", 30)}})
	add("truenas", "NAS", "Storage", url.Values{"host": {"10.0.0.2"}, "secret": {strings.Repeat("b", 30)}})
	add("homeassistant", "Home Assistant", "", url.Values{"url": {"http://10.0.0.9:8123"}, "secret": {strings.Repeat("c", 30)}})
	for i, a := range [][3]string{{"Proxmox", "https://10.0.0.5:8006", "🖥"}, {"TrueNAS", "http://10.0.0.2", "💾"}, {"Home Assistant", "http://10.0.0.9:8123", "🏠"}, {"Immich", "http://10.0.0.6:2283", "📷"}, {"AdGuard", "http://10.0.0.3", "🛡"}, {"it-tools", "http://10.0.0.7", ""}} {
		sys := "0"
		if i < 4 {
			sys = strconv.Itoa(i + 1)
		}
		h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {a[0]}, "url_new": {a[1]}, "icon_new": {a[2]}, "sub_new": {map[bool]string{true: "Infrastructure", false: ""}[i < 3]}, "sys_new": {sys}, "check_new": {"1"}, "group_new": {map[bool]string{true: "Infrastructure", false: "Apps"}[i < 3]}})
	}
	h.post("/bookmarks", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Proxmox docs"}, "url_new": {"https://pve.proxmox.com/wiki"}, "group_new": {"Docs"}})
	h.post("/bookmarks", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Homelab subreddit"}, "url_new": {"https://reddit.com/r/homelab"}, "group_new": {"Docs"}})
	h.post("/widgets", url.Values{"csrf": {tok}, "act": {"save"}, "type_new": {"syslist"}})
	h.post("/widgets", url.Values{"csrf": {tok}, "act": {"save"}, "type_new": {"clock"}, "tz_new": {"Europe/London"}})
	h.post("/widgets", url.Values{"csrf": {tok}, "act": {"save"}, "type_new": {"containers"}, "title_new": {"Containers"}})
	h.post("/widgets", url.Values{"csrf": {tok}, "act": {"save"}, "type_new": {"note"}, "title_new": {"Reminder"}, "text_new": {"Renew the TrueNAS cert in March."}})
	h.post("/views/save", url.Values{"csrf": {tok}, "name": {"Needs updates"}, "path": {"/systems"}, "query": {"updates=pending"}})
	h.post("/widgets", url.Values{"csrf": {tok}, "act": {"save"}, "type_new": {"lhealth"}})
	h.post("/scan", url.Values{"csrf": {tok}})
	for i := 0; i < 100 && h.srv.Runner.Running(); i++ {
		time.Sleep(50 * time.Millisecond)
	}

	type shot struct{ name, path string }
	pages := []shot{{"overview", "/"}, {"overview-edit", "/?edit=1"}, {"systems", "/systems"}, {"automation", "/automation"}, {"automation-scripts", "/automation?view=scripts"}, {"automation-jobs", "/automation?view=jobs"}, {"settings", "/settings"}, {"settings-appearance", "/settings/appearance"},
		{"settings-alerts", "/settings/alerts"}, {"settings-credentials", "/settings/credentials"}, {"settings-audit", "/settings/audit"}, {"settings-backup", "/settings/backup"},
		{"start", "/start"}, {"board", "/board"}, {"apps", "/apps"}, {"bookmarks", "/bookmarks"}, {"arrange", "/arrange"}, {"form-docker", "/systems/new?kind=docker"}}
	if _, _, loc := h.get("/updates/start?sel=1"); strings.HasPrefix(loc, "/updates/") {
		pages = append(pages, shot{"update-dialog", loc})
	}
	for _, theme := range []string{"light", "dark", "dev"} {
		h.st.SetSetting("ui_theme", theme)
		h.st.SetSetting("ui_match", "0")
		for _, p := range pages {
			_, body, _ := h.get(p.path)
			body = strings.ReplaceAll(strings.ReplaceAll(body, `"/static/`, `"./static/`), `"/board.css"`, `"./board.css"`)
			os.MkdirAll(dir, 0o755)
			if err := os.WriteFile(filepath.Join(dir, p.name+"-"+theme+".html"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	// the sign-in page needs no session
	anon := newHarness(t)
	_, body, _ := anon.get("/setup")
	os.WriteFile(filepath.Join(dir, "setup-light.html"), []byte(strings.ReplaceAll(body, `"/static/`, `"./static/`)), 0o644)
	os.MkdirAll(filepath.Join(dir, "static"), 0o755)
	_, bcss, _ := h.get("/board.css")
	os.WriteFile(filepath.Join(dir, "board.css"), []byte(bcss), 0o644)
	for _, f := range []string{"style.css", "icon.svg", "board.js"} {
		b, _ := os.ReadFile(filepath.Join("static", f))
		os.WriteFile(filepath.Join(dir, "static", f), b, 0o644)
	}
}
