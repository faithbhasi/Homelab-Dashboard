package web

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The launcher: apps the person opens from the overview. Each app is a name, a link, a short icon
// (an emoji or a few letters, because the page may not load remote images), an optional group, an
// optional up/down check, and an optional link to a monitored system so its updates and the Patch
// button show on the tile. The list is in the apps table; items.go reads and writes it.

const maxApps = 200

type App struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Sub       string `json:"sub,omitempty"` // a short line under the name
	Icon      string `json:"icon,omitempty"`
	Logo      int64  `json:"logo,omitempty"`    // an uploaded or pasted image (the logos table)
	Builtin   string `json:"builtin,omitempty"` // a key of the built-in icon set
	Group     string `json:"group,omitempty"`
	Container string `json:"container,omitempty"` // a container (name or image) on that Docker system; the update badge follows it
	System    int64  `json:"system,omitempty"`    // a monitored system this app runs on or is, 0 for none
	Check     bool   `json:"check,omitempty"`     // probe the address to show a status dot
	Item      int64  `json:"-"`                   // the container, guest or system it was made for; its name and address are the item's
}

// validAppURL accepts only web addresses, so a tile can never carry a javascript: or file: link.
func validAppURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw != "" && !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || len(raw) > 500 {
		return "", false
	}
	return u.String(), true
}

func clipRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

// ---- status probe: a short GET from the server, cached so a page load never waits on a dead app.

type probeRes struct {
	up bool
	at time.Time
}

var (
	probeMu    sync.Mutex
	probeCache = map[string]probeRes{}
)

func probeOnce(raw string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		return false
	}
	// Reachability only: nothing is sent or read, so self-signed certificates are fine, and a
	// redirect to a login page still counts as up.
	c := &http.Client{Timeout: 2 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < 500
}

func probeAll(urls []string) map[string]bool {
	out := map[string]bool{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, u := range urls {
		probeMu.Lock()
		c, ok := probeCache[u]
		probeMu.Unlock()
		if ok && time.Since(c.at) < 30*time.Second {
			mu.Lock()
			out[u] = c.up
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			up := probeOnce(u)
			probeMu.Lock()
			probeCache[u] = probeRes{up, time.Now()}
			probeMu.Unlock()
			mu.Lock()
			out[u] = up
			mu.Unlock()
		}(u)
	}
	wg.Wait()
	return out
}

// ---- tiles

type appTile struct {
	App
	Glyph    string
	LogoID   int64         // draw this uploaded image instead of the glyph
	IconSVG  template.HTML // or this built-in icon
	Hue      int
	State    string // up, down, or "" when not checked
	SysName  string
	Pending  int
	SysState string // the linked system's status: ok, updates, failed, unchecked
	PatchURL string
}

type appGroup struct {
	Name  string
	Cols  int    // 0 lets the browser decide
	Size  string // s, m or l
	Tiles []appTile
}

func (s *Server) appTiles(cs []card, q string) []appGroup {
	apps := s.loadApps()
	byID := map[int64]card{}
	for _, c := range cs {
		byID[c.T.ID] = c
	}
	var urls []string
	statusOff := s.Store.Setting("board_status_off", "") == "1"
	for _, a := range apps {
		if a.Check && !statusOff {
			urls = append(urls, a.URL)
		}
	}
	up := probeAll(urls)
	q = strings.ToLower(strings.TrimSpace(q))
	idx := map[string]int{}
	gcfg := s.groupCfgs()
	var out []appGroup
	for _, a := range apps {
		if q != "" && !strings.Contains(strings.ToLower(a.Name+" "+a.Sub+" "+a.Group), q) {
			continue
		}
		t := appTile{App: a, Glyph: a.Icon, Hue: hue(a.Name)}
		if t.Glyph == "" {
			t.Glyph = initials(a.Name)
		}
		if a.Logo > 0 {
			t.LogoID = a.Logo
		} else if svg, ok := builtinIcon(a.Builtin); ok {
			t.IconSVG = svg
		}
		if a.Check && !statusOff {
			t.State = "down"
			if up[a.URL] {
				t.State = "up"
			}
		}
		if c, ok := byID[a.System]; ok {
			t.SysName, t.Pending, t.SysState = c.T.Name, c.Pending, c.Status
			if c.T.Kind == "docker" {
				// a Docker system's pending count belongs to its containers: only the linked container shows it
				t.Pending = appPending(a.Container, c.R)
			}
			t.PatchURL = "/updates/start?sel=" + strconv.FormatInt(c.T.ID, 10)
			if c.T.Kind == "docker" && a.Container != "" {
				t.PatchURL += "%3Ac%3A" + url.QueryEscape(a.Container)
			}
		}
		i, ok := idx[a.Group]
		if !ok {
			i = len(out)
			idx[a.Group] = i
			gc := gcfg[orStr(a.Group, "Apps")]
			out = append(out, appGroup{Name: a.Group, Cols: gc.Cols, Size: orStr(gc.Size, "m")})
		}
		out[i].Tiles = append(out[i].Tiles, t)
	}
	return out
}

// initials is what a tile shows when it has no picture or icon: the first and last letter of a one-word
// name ("Plex" is PX), the first letters of the first and last word of a longer one ("Home Assistant" is
// HA), and the one letter of a one-letter name. It works on characters, not bytes, so it suits any script.
func initials(name string) string {
	name, _, _ = strings.Cut(name, " (") // a VM is called "dns (110)"
	f := strings.Fields(name)
	up := func(r rune) string { return strings.ToUpper(string(r)) }
	switch len(f) {
	case 0:
		return "?"
	case 1:
		r := []rune(f[0])
		if len(r) == 1 {
			return up(r[0])
		}
		return up(r[0]) + up(r[len(r)-1])
	}
	a, b := []rune(f[0]), []rune(f[len(f)-1])
	return up(a[0]) + up(b[0])
}

// logoTile is the one small square every named thing wears: its picture, its built-in icon or its initials.
type logoTile struct {
	Hue    int // 0..11, a static class, so no inline style is needed
	Glyph  string
	LogoID int64
	SVG    template.HTML
}

func tileOf(name string, logo int64, builtin, icon string) logoTile {
	t := logoTile{Hue: hue(name) % 12, Glyph: strings.TrimSpace(icon), LogoID: logo}
	if t.Glyph == "" {
		t.Glyph = initials(name)
	}
	if logo == 0 {
		if svg, ok := builtinIcon(builtin); ok {
			t.SVG = svg
		}
	}
	return t
}

func hue(s string) int {
	h := 0
	for _, r := range s {
		h = (h*31 + int(r)) % 360
	}
	return h
}

// ---- manage page

type sysOpt struct {
	ID   int64
	Name string
}

func (s *Server) sysOptions() []sysOpt {
	cs, _ := s.cards()
	var o []sysOpt
	for _, c := range cs {
		o = append(o, sysOpt{c.T.ID, c.T.Name + " (" + c.Spec.Title + ")"})
	}
	return o
}

func (s *Server) appsForm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	logos, _ := s.Store.Logos()
	s.render(w, r, ses, "apps", 200, map[string]any{"Title": "Apps", "PasteJS": true, "Logos": logos, "Builtins": builtinIcons, "Apps": s.loadApps(), "Systems": s.sysOptions(), "Flash": flashFrom(r), "Err": r.URL.Query().Get("e")})
}

func (s *Server) appsPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.appsMu.Lock()
	defer s.appsMu.Unlock()
	apps := s.loadApps()
	sysOK := map[int64]bool{}
	for _, o := range s.sysOptions() {
		sysOK[o.ID] = true
	}
	read := func(p string, a App) (App, string) {
		a.Name = clipRunes(r.FormValue("name_"+p), 40)
		a.Icon = clipRunes(r.FormValue("icon_"+p), 4)
		a.Logo, a.Builtin = 0, ""
		switch v := r.FormValue("logo_" + p); {
		case strings.HasPrefix(v, "l:"):
			if id, _ := strconv.ParseInt(v[2:], 10, 64); id > 0 {
				if _, err := s.Store.Logo(id); err == nil {
					a.Logo = id
				}
			}
		case strings.HasPrefix(v, "i:"):
			if _, ok := builtinIcon(v[2:]); ok {
				a.Builtin = v[2:]
			}
		}
		if f, hdr, err := r.FormFile("file_" + p); err == nil {
			id, msg := s.storeLogoFile(f, hdr.Filename)
			f.Close()
			if msg != "" {
				return a, a.Name + ": " + msg
			}
			a.Logo, a.Builtin = id, ""
		}
		a.Sub = clipRunes(r.FormValue("sub_"+p), 60)
		a.Group = clipRunes(r.FormValue("group_"+p), 40)
		a.Check = r.FormValue("check_"+p) == "1"
		a.System, _ = strconv.ParseInt(r.FormValue("sys_"+p), 10, 64)
		if !sysOK[a.System] {
			a.System = 0
		}
		a.Container = clipRunes(strings.TrimSpace(r.FormValue("ctr_"+p)), 80)
		if a.System == 0 {
			a.Container = ""
		}
		u, ok := validAppURL(r.FormValue("url_" + p))
		if a.Name == "" {
			return a, "Every app needs a name."
		}
		if !ok {
			return a, a.Name + ": the address must be an http or https link."
		}
		a.URL = u
		return a, ""
	}
	for i := range apps {
		if _, sent := r.Form["name_"+strconv.Itoa(apps[i].ID)]; !sent {
			continue // not in this form, keep as it is
		}
		a, msg := read(strconv.Itoa(apps[i].ID), apps[i])
		if msg != "" {
			s.fail(w, r, ses, 400, msg)
			return
		}
		apps[i] = a
	}
	act := r.FormValue("act")
	if r.FormValue("name_new") != "" || r.FormValue("url_new") != "" {
		next := 1
		for _, a := range apps {
			if a.ID >= next {
				next = a.ID + 1
			}
		}
		a, msg := read("new", App{ID: next})
		if msg != "" {
			s.fail(w, r, ses, 400, msg)
			return
		}
		apps = append(apps, a)
	}
	if dir, ids, ok := strings.Cut(act, ":"); ok {
		id, _ := strconv.Atoi(ids)
		for i := range apps {
			if apps[i].ID != id {
				continue
			}
			switch dir {
			case "delete":
				apps = append(apps[:i], apps[i+1:]...)
			case "up":
				if i > 0 {
					apps[i], apps[i-1] = apps[i-1], apps[i]
				}
			case "down":
				if i+1 < len(apps) {
					apps[i], apps[i+1] = apps[i+1], apps[i]
				}
			}
			break
		}
	}
	if len(apps) > maxApps {
		s.fail(w, r, ses, 400, "That is more than 200 apps.")
		return
	}
	if err := s.saveApps(apps); err != nil {
		s.fail(w, r, ses, 500, err.Error())
		return
	}
	s.Store.Audit(s.actor(ses), "apps-edited", "")
	if act == "done" {
		redirect(w, r, "/")
		return
	}
	redirect(w, r, "/apps"+flashParam("saved"))
}

// appPending is 1 when the container an app is linked to (by name, or by part of its image) has a
// pending image update, and 0 otherwise, including when the app is linked to no container.
func appPending(ctr string, r *store.ResultRow) int {
	ctr = strings.ToLower(strings.TrimSpace(ctr))
	if ctr == "" || r == nil {
		return 0
	}
	for _, p := range r.Pending {
		name, _, _ := strings.Cut(p, ": ")
		if strings.ToLower(name) == ctr || strings.Contains(strings.ToLower(p), ctr) {
			return 1
		}
	}
	return 0
}

// appsOrder saves a new order and grouping of the apps from the Overview in edit mode. The body is a list of
// {id, group} in the order wanted; apps it does not name keep their place after those it does.
func (s *Server) appsOrder(w http.ResponseWriter, r *http.Request, ses *Sess) {
	reply := func(code int, msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]any{"ok": code == 200, "error": msg})
	}
	if c, m := s.act(r, ses); c != 0 {
		reply(c, m)
		return
	}
	var want []struct {
		ID    int    `json:"id"`
		Group string `json:"group"`
	}
	if err := json.Unmarshal([]byte(r.FormValue("order")), &want); err != nil || len(want) > 200 {
		reply(400, "That order could not be read.")
		return
	}
	s.appsMu.Lock()
	defer s.appsMu.Unlock()
	apps := s.loadApps()
	byID := map[int]App{}
	for _, a := range apps {
		byID[a.ID] = a
	}
	var out []App
	seen := map[int]bool{}
	for _, w := range want {
		if a, ok := byID[w.ID]; ok && !seen[w.ID] {
			seen[w.ID] = true
			a.Group = clipRunes(w.Group, 40)
			out = append(out, a)
		}
	}
	for _, a := range apps {
		if !seen[a.ID] {
			out = append(out, a)
		}
	}
	if err := s.saveApps(out); err != nil {
		reply(500, err.Error())
		return
	}
	s.Store.Audit(s.actor(ses), "apps-reordered", "")
	reply(200, "")
}
