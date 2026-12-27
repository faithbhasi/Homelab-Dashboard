package web

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The launcher: apps the person opens from the overview. Each app is a name, a link, a short icon
// (an emoji or a few letters, because the page may not load remote images), an optional group, an
// optional up/down check, and an optional link to a monitored system so its updates and the Patch
// button show on the tile. The list is in the apps table; items.go reads and writes it.

const maxApps = 500 // links that were bookmarks count too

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
	Dot string // ok, warn, bad or ""
	HC  HC
}

type appGroup struct {
	Name  string
	Cols  int    // 0 lets the page decide
	Size  string // s, m or l
	Tiles []appTile
}

// rowOf finds the row of the systems table an app belongs to: the item it was made for, else the container or the
// system the owner linked. A container is named by its name or by a part of its image; the name wins.
func rowOf(a App, groups []sysGroup) *sysRow {
	want := strings.ToLower(a.Container)
	var byImage *sysRow
	for i := range groups {
		g := &groups[i]
		if a.Item != 0 && g.Host.ItemID == a.Item || a.Item == 0 && want == "" && a.System != 0 && a.System == g.Host.HostID {
			return &g.Host
		}
		for j := range g.Children {
			c := &g.Children[j]
			linked := a.Item == 0 && want != "" && a.System == c.HostID && c.Kind == "container"
			if a.Item != 0 && c.ItemID == a.Item || linked && strings.ToLower(c.Name) == want {
				return c
			}
			if linked && byImage == nil && strings.Contains(strings.ToLower(c.Sub), want) {
				byImage = c
			}
		}
	}
	return byImage
}

func (s *Server) appTiles(groups []sysGroup, q string) []appGroup {
	apps := s.loadApps()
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
	gcfg, tile := s.groupCfgs(), s.appearance().Tile
	var out []appGroup
	for _, a := range apps {
		if q != "" && !strings.Contains(strings.ToLower(a.Name+" "+a.Sub+" "+a.Group), q) {
			continue
		}
		t := appTile{App: a, HC: hcd("tile-"+strconv.Itoa(a.ID), a.Name).withFoot(a.Sub)}
		add := func(k, v string) {
			if v != "" {
				t.HC.Rows = append(t.HC.Rows, HCRow{k, v})
			}
		}
		page := ""
		if a.Check && !statusOff {
			t.Dot, page = "ok", "Page answers"
			if !up[a.URL] {
				t.Dot, page = "bad", "Page does not answer"
			}
		}
		if r := rowOf(a, groups); r != nil {
			state := r.StateText
			switch {
			case r.State == "off": // its page cannot answer
				t.Dot = "off"
			case t.Dot != "bad":
				t.Dot = r.State
			case r.State != "bad": // it runs, but its page is down
				state += ", page does not answer"
			}
			add("Status", state)
			if r.R.CPUPct > 0 {
				add("CPU", fmtPct(r.R.CPUPct))
			}
			if r.R.MemMax > 0 {
				add("RAM", fmtBytes(r.R.MemUsed)+" of "+fmtBytes(r.R.MemMax))
			}
			add("Disk", diskText(r.R))
			upd := map[string]string{"current": "Up to date", "local": "Built locally", "failed": "Could not check", "": "Not checked"}[r.UpdKind]
			if r.Pending > 0 {
				upd = strconv.Itoa(r.Pending) + " available"
			}
			if r.UpdKind != "off" {
				add("Updates", upd)
			}
			chk, pat := "Never", "Unknown"
			if !r.Checked.IsZero() {
				chk = fmtAgo(r.Checked)
			}
			if !r.Patched.IsZero() {
				pat = r.Patched.Format("2 Jan 2006")
			}
			add("Last checked", chk)
			add("Last patched", pat)
			add("Host", orStr(r.Host, r.Name))
		} else {
			add("Status", page)
			add("Address", a.URL)
		}
		i, ok := idx[a.Group]
		if !ok {
			i = len(out)
			idx[a.Group] = i
			gc := gcfg[orStr(a.Group, "Apps")]
			out = append(out, appGroup{Name: a.Group, Cols: gc.Cols, Size: orStr(gc.Size, tile)})
		}
		out[i].Tiles = append(out[i].Tiles, t)
	}
	// tiles without a group have no heading, so they come first and are not taken for a part of the group before
	slices.SortStableFunc(out, func(a, b appGroup) int { return cmp.Compare(min(len(a.Name), 1), min(len(b.Name), 1)) })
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
	s.render(w, r, ses, "apps", 200, map[string]any{"Title": "Apps and bookmarks", "Apps": s.loadApps(), "Systems": s.sysOptions(), "Flash": flashFrom(r), "Err": r.URL.Query().Get("e")})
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
		s.fail(w, r, ses, 400, "That is more than "+strconv.Itoa(maxApps)+" apps.")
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
	if err := json.Unmarshal([]byte(r.FormValue("order")), &want); err != nil || len(want) > maxApps {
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
