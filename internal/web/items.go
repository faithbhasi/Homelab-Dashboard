package web

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/runner"
	"github.com/faithbhasi/lighthouse/internal/store"
)

// What a check finds on a system is kept in the items table and an app tile is made for what has a web
// page. A tile linked to an item takes its name and address from the item, so there is one place for each.

func (s *Server) loadApps() []App {
	tiles, _ := s.Store.Tiles("app")
	its, _ := s.Store.Items(0)
	byID := map[int64]store.Item{}
	for _, i := range its {
		byID[i.ID] = i
	}
	out := make([]App, 0, len(tiles))
	for _, t := range tiles {
		var a App
		if t.Detected != "" {
			json.Unmarshal([]byte(t.Detected), &a)
		}
		it, linked := byID[t.Item]
		if linked && t.Detected != "" {
			a.Group = it.Group()
		}
		json.Unmarshal([]byte(t.Edited), &a)
		a.ID = t.ID
		if linked {
			a.Item, a.Name = t.Item, tileName(it)
			if u := it.URL(); u != "" {
				a.URL = u
			}
		}
		out = append(out, a)
	}
	return out
}

// saveApps replaces the list. The name and address of a linked tile go to its item, and an item whose tile
// is no longer in the list gets none again. Callers that read the list first hold appsMu.
func (s *Server) saveApps(list []App) error {
	old, err := s.Store.Tiles("app")
	if err != nil {
		return err
	}
	was := map[int]store.Tile{}
	for _, t := range old {
		was[t.ID] = t
	}
	kept := map[int64]bool{}
	seen := map[int]bool{}
	top := s.Store.NewTileID() - 1
	for _, a := range list {
		top = max(top, a.ID)
	}
	tiles := make([]store.Tile, 0, len(list))
	for _, a := range list {
		if a.ID <= 0 || seen[a.ID] { // an imported list can hold the same id twice
			top++
			a.ID = top
		}
		seen[a.ID] = true
		t := store.Tile{ID: a.ID}
		it, err := s.Store.Item(a.Item)
		if a.Item > 0 && err == nil {
			kept[a.Item] = true
			t.Item = a.Item
			ch := map[string]string{}
			if a.Name != tileName(it) {
				ch["name"] = a.Name
			}
			if a.URL != it.URL() {
				ch["url"] = a.URL
			}
			if len(ch) > 0 {
				if err := s.Store.EditItem(it.ID, ch); err != nil {
					return err
				}
			}
			if o := was[a.ID]; o.Item == a.Item {
				t.Detected = o.Detected
			}
		}
		if t.Detected != "" {
			t.Edited = tileEdits(a, t.Detected, it.Group())
		} else {
			b, _ := json.Marshal(a)
			t.Edited = string(b)
		}
		tiles = append(tiles, t)
	}
	for _, t := range old {
		if t.Item > 0 && !kept[t.Item] {
			if err := s.Store.SetItemTile(t.Item, -1); err != nil {
				return err
			}
		}
	}
	return s.Store.SaveTiles("app", tiles)
}

// tileEdits is what the owner changed on a tile Lighthouse made, as JSON.
func tileEdits(a App, detected, group string) string {
	var d App
	json.Unmarshal([]byte(detected), &d)
	d.Group = group
	out := map[string]any{}
	av, dv := reflect.ValueOf(a), reflect.ValueOf(d)
	for i := range av.NumField() {
		key, _, _ := strings.Cut(av.Type().Field(i).Tag.Get("json"), ",")
		if key == "-" || key == "id" || key == "name" || key == "url" {
			continue
		}
		if v := av.Field(i).Interface(); v != dv.Field(i).Interface() {
			out[key] = v
		}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func askTilesKey(tid int64) string { return "ask_tiles:" + strconv.FormatInt(tid, 10) }

// afterCheck runs after each good check of a system.
func (s *Server) afterCheck(ctx context.Context, t *store.Target, res checks.Result) {
	s.syncItems(ctx, t, res)
	if err := s.Sched.ArmFound(ctx, t.ID, checks.Applying(res.Pending, res.Resources), res.Partial); err != nil {
		s.Store.Audit("schedule", "window-sync-failed", t.Name+": "+err.Error())
	}
}

// ownLink is the address of a system's own web page.
func ownLink(t *store.Target) string {
	raw := t.Config["url"]
	switch t.Kind {
	case "truenas":
		h := t.Config["host"]
		for _, p := range []string{"https://", "http://", "wss://", "ws://"} {
			h = strings.TrimPrefix(h, p)
		}
		raw = "https://" + h
	case "linux":
		h := t.Config["addr"]
		if x, _, err := net.SplitHostPort(h); err == nil {
			h = x
		}
		if strings.Contains(h, ":") {
			h = "[" + strings.Trim(h, "[]") + "]"
		}
		raw = "http://" + h
	case "docker":
		return "" // its address is the socket proxy, not a page
	}
	u, ok := validAppURL(raw)
	if !ok {
		return ""
	}
	return u
}

// syncItems stores what the check found, finds out which addresses are web pages, and makes the tiles.
func (s *Server) syncItems(ctx context.Context, t *store.Target, res checks.Result) {
	host := checks.Found{Kind: "host", Name: t.Name, Group: t.Config["group"], Version: res.Installed, Patched: res.Patched}
	if t.Kind != "docker" { // what waits on a Docker host is its containers' images
		for _, p := range res.Pending {
			p, _, _ = strings.Cut(p, " -> ") // without the new version, which can change while it waits
			host.Waiting = append(host.Waiting, p)
		}
	}
	if l := ownLink(t); l != "" {
		host.Links = []string{l}
	}
	found := append([]checks.Found{host}, res.Found...)
	if t.Kind == "docker" { // until the owner types another group
		for i := range found[1:] {
			found[i+1].Group = t.Name
		}
	}
	if err := s.Store.SyncItems(t.ID, found, res.FoundAll); err != nil {
		return
	}
	its, _ := s.Store.Items(t.ID)
	s.findPages(ctx, t.Kind, its)
	s.makeTiles(t.ID, false)
}

func (s *Server) findPages(ctx context.Context, kind string, its []store.Item) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, i := range its {
		if i.Detected.URL != "" || len(i.Detected.Links) == 0 || i.Missing {
			continue
		}
		if i.Kind == "host" && kind != "linux" { // the address the owner typed is its web page
			s.Store.SetItemURL(i.ID, i.Detected.Links[0], true)
			continue
		}
		if i.Detected.Tries >= maxTries || (i.Kind != "host" && i.Detected.State != "running") {
			continue
		}
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			u, seen := checks.WebPage(ctx, i.Detected.Links)
			s.Store.SetItemURL(i.ID, u, seen)
		})
	}
	wg.Wait()
}

// maxTries is how many checks ask the same ports for a web page: a database should not get a strange
// request every few minutes for ever, but a slow starter deserves a second look. One more than it was before
// unreachable pages were guessed, so what had used up its tries is asked once more.
const maxTries = 4

// makeTiles gives every item with a web page a tile, unless the owner said no or has not been asked yet.
// An app the owner already made for the same container is linked to it instead.
func (s *Server) makeTiles(tid int64, chosen bool) {
	s.appsMu.Lock()
	defer s.appsMu.Unlock()
	its, err := s.Store.Items(tid)
	if err != nil {
		return
	}
	apps := s.loadApps()
	tiles, err := s.Store.Tiles("app")
	if err != nil {
		return
	}
	ask := !chosen && s.Store.Setting(askTilesKey(tid), "") == "1"
	top := s.Store.NewTileID() - 1
	hasTile := map[int64]bool{}
	for _, t := range tiles {
		hasTile[t.Item] = true
	}
	changed := false
	for _, it := range its {
		if it.Missing || it.Tile != 0 || hasTile[it.ID] {
			continue
		}
		delete(it.Edited, "logo") // a picture is no reason to leave the owner's app for this container unlinked
		ctr := it.Key             // empty for the system itself
		if n := slices.IndexFunc(apps, func(a App) bool {
			return a.Item == 0 && a.System == tid && a.Container == ctr && (ctr != "" || ownLinkIs(it, a.URL))
		}); n >= 0 && len(it.Edited) == 0 {
			s.Store.EditItem(it.ID, map[string]string{"name": apps[n].Name, "url": apps[n].URL})
			s.Store.SetItemTile(it.ID, 1)
			apps[n].Item, tiles[n].Item = it.ID, it.ID
			changed = true
			continue
		}
		if ask || it.URL() == "" || len(tiles) >= maxApps {
			continue
		}
		top++
		tiles = append(tiles, tileFor(it, top))
		s.Store.SetItemTile(it.ID, 1)
		changed = true
	}
	if changed {
		s.Store.SaveTiles("app", tiles)
	}
}

var serverRe = regexp.MustCompile(`[-_](server|webserver|web|app|ui|frontend)([-_]\d+)?$`)

// tileName is what a tile is called until the owner names it: "immich" for the container immich_server of the
// Compose project immich. The systems table keeps the container's own name.
func tileName(it store.Item) string {
	if n := it.Name(); it.Kind != "container" || n != it.Detected.Name || serverRe.ReplaceAllString(n, "") != it.Project || it.Project == "" {
		return n
	}
	return it.Project
}

func tileFor(it store.Item, id int) store.Tile {
	b, _ := json.Marshal(App{Name: tileName(it), URL: it.URL(), System: it.TargetID, Container: it.Key, Check: !it.Detected.Blind})
	return store.Tile{ID: id, Item: it.ID, Detected: string(b), Edited: "{}"}
}

func ownLinkIs(it store.Item, url string) bool {
	return strings.TrimRight(it.Detected.URL, "/") == strings.TrimRight(url, "/")
}

// ---- choosing tiles

type foundRow struct {
	Key, Name, Group, Image, URL string
	On                           bool
}

type foundList struct {
	What  string // "Found 10 containers. 6 have a web page."
	Pages []foundRow
	Rest  []foundRow
}

func foundText(n, pages int) string {
	have := " have"
	if pages == 1 {
		have = " has"
	}
	return "Found " + plural(n, "container", "containers") + ". " + strconv.Itoa(pages) + have + " a web page."
}

// findWait is how long an address may take to list its containers. The connection test (45 s) follows in the
// same request when it does not answer, and a page must be written within 60 s.
var findWait = 10 * time.Second

// previewFound looks at a Docker host that is being added, before anything is saved.
func (s *Server) previewFound(ctx context.Context, cfg map[string]string) (*foundList, error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	lctx, lcancel := context.WithTimeout(ctx, findWait)
	fs, err := checks.DockerFound(lctx, dockerClient(), cfg["url"], runner.DockerHost(cfg))
	lcancel()
	if err != nil {
		return nil, err
	}
	rows := make([]foundRow, len(fs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for n, f := range fs {
		rows[n] = foundRow{Key: f.Project + "/" + f.Key, Name: f.Name, Group: f.Project, Image: f.Image, On: true}
		if len(f.Links) == 0 || f.State != "running" {
			continue
		}
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			rows[n].URL, _ = checks.WebPage(ctx, f.Links)
		})
	}
	wg.Wait()
	l := &foundList{}
	for _, r := range rows {
		if r.URL != "" {
			l.Pages = append(l.Pages, r)
		} else {
			l.Rest = append(l.Rest, r)
		}
	}
	l.What = foundText(len(rows), len(l.Pages))
	return l, nil
}

// applyPicks stores the ticks of a list of pages: shown is every page on it, ticked the ones wanted. An
// item is named by its id, or by "project/name" while its system was not saved yet.
func (s *Server) applyPicks(tid int64, shown, ticked []string) {
	its, _ := s.Store.Items(tid)
	for _, it := range its {
		id, key := strconv.FormatInt(it.ID, 10), it.Project+"/"+it.Key
		if it.Tile == 0 && (slices.Contains(shown, id) && !slices.Contains(ticked, id) || slices.Contains(shown, key) && !slices.Contains(ticked, key)) {
			s.Store.SetItemTile(it.ID, -1)
		}
	}
	s.Store.SetSetting(askTilesKey(tid), "")
	s.makeTiles(tid, true)
}

type tileOffer struct {
	ID   int64
	Name string
	What string
	Rows []foundRow
}

// tileOffers lists the systems from before the upgrade, or whose first check failed, that have pages
// without a tile.
func (s *Server) tileOffers() []tileOffer {
	ts, _ := s.Store.Targets()
	var out []tileOffer
	for _, t := range ts {
		if s.Store.Setting(askTilesKey(t.ID), "") != "1" {
			continue
		}
		its, _ := s.Store.Items(t.ID)
		o := tileOffer{ID: t.ID, Name: t.Name}
		n := 0
		for _, i := range its {
			if i.Kind == "container" {
				n++
			}
			if i.URL() != "" && i.Tile == 0 && !i.Missing {
				o.Rows = append(o.Rows, foundRow{Key: strconv.FormatInt(i.ID, 10), Name: i.Name(), Group: i.Group(), Image: i.Detected.Image, URL: i.URL(), On: true})
			}
		}
		if n > 0 {
			o.What = foundText(n, len(o.Rows))
		}
		if len(o.Rows) > 0 {
			out = append(out, o)
		}
	}
	return out
}

func (s *Server) offerNames() string {
	var n []string
	for _, o := range s.tileOffers() {
		n = append(n, o.Name)
	}
	return strings.Join(n, ", ")
}

func (s *Server) registerItemRoutes() {
	s.mux.HandleFunc("GET /tiles/choose", s.protected(func(w http.ResponseWriter, r *http.Request, ses *Sess) {
		s.render(w, r, ses, "tiles_choose", 200, map[string]any{"Title": "Choose tiles", "Offers": s.tileOffers()})
	}))
	s.mux.HandleFunc("POST /tiles/choose", s.protected(s.tilesChoose))
	s.mux.HandleFunc("GET /items/{id}", s.protected(func(w http.ResponseWriter, r *http.Request, ses *Sess) {
		it, ok := s.itemFrom(w, r, ses)
		if ok {
			s.renderItem(w, r, ses, it, "", 200)
		}
	}))
	s.mux.HandleFunc("POST /items/{id}", s.protected(s.itemPost))
	s.mux.HandleFunc("POST /items/{id}/logo", s.protected(s.itemLogo))
}

func (s *Server) tilesChoose(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if c, m := s.act(r, ses); c != 0 {
		s.fail(w, r, ses, c, m)
		return
	}
	n := len(s.loadApps())
	for _, o := range s.tileOffers() {
		s.applyPicks(o.ID, r.Form["page"], r.Form["tile"])
	}
	s.Store.Audit(s.actor(ses), "tiles-chosen", plural(len(s.loadApps())-n, "tile", "tiles")+" added")
	redirect(w, r, "/systems"+flashParam("saved"))
}

func (s *Server) itemFrom(w http.ResponseWriter, r *http.Request, ses *Sess) (store.Item, bool) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	it, err := s.Store.Item(id)
	if err != nil {
		s.fail(w, r, ses, 404, "That is not in the list any more.")
	}
	return it, err == nil
}

func (s *Server) renderItem(w http.ResponseWriter, r *http.Request, ses *Sess, it store.Item, msg string, code int) {
	d := map[string]any{"Title": "Edit " + it.Name(), "Error": msg}
	s.itemForm(d, it)
	s.render(w, r, ses, "item", code, d)
}

// itemForm adds what the form of a container, VM or LXC needs.
func (s *Server) itemForm(d map[string]any, it store.Item) {
	if t, err := s.Store.Target(it.TargetID); err == nil {
		d["Where"] = t.Name
	}
	d["I"], d["HasTile"] = it, slices.ContainsFunc(s.loadApps(), func(a App) bool { return a.Item == it.ID })
}

func (s *Server) itemPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	it, ok := s.itemFrom(w, r, ses)
	if !ok {
		return
	}
	bad := func(code int, msg string) { s.renderItem(w, r, ses, it, msg, code) }
	if c, m := s.act(r, ses); c != 0 {
		bad(c, m)
		return
	}
	if r.FormValue("act") == "remove" {
		if !it.Missing {
			bad(400, "It is still there, so it stays in the list.")
			return
		}
		s.Store.DeleteItem(it.ID)
		s.Store.Audit(s.actor(ses), "item-removed", it.Name())
		redirect(w, r, "/systems"+flashParam("deleted"))
		return
	}
	vals := map[string]string{}
	switch f := r.FormValue("reset"); f {
	case "name":
		vals[f] = it.Detected.Name
	case "group":
		vals[f] = it.Detected.Group
	case "url":
		vals[f] = it.Detected.URL
	case "":
		vals["name"], vals["group"] = clipRunes(r.FormValue("name"), 40), clipRunes(r.FormValue("group"), 40)
		vals["url"] = strings.TrimSpace(orStr(r.FormValue("link"), r.FormValue("url")))
		if vals["name"] == "" {
			bad(400, "It needs a name.")
			return
		}
		if vals["url"] != "" {
			u, ok := validAppURL(vals["url"])
			if !ok {
				bad(400, "The address must be an http or https link.")
				return
			}
			vals["url"] = u
		}
	default:
		bad(400, "Unknown detail.")
		return
	}
	if err := s.Store.EditItem(it.ID, vals); err != nil {
		bad(500, err.Error())
		return
	}
	if r.FormValue("reset") == "" {
		s.setTile(it.ID, r.FormValue("tile") == "1")
	}
	s.Store.Audit(s.actor(ses), "item-edited", it.Name())
	redirect(w, r, "/systems"+flashParam("saved"))
}

// itemLogo saves the logo of a system, container, VM or LXC, from its details popup.
func (s *Server) itemLogo(w http.ResponseWriter, r *http.Request, ses *Sess) {
	it, ok := s.itemFrom(w, r, ses)
	if !ok {
		return
	}
	if c, m := s.act(r, ses); c != 0 {
		s.fail(w, r, ses, c, m)
		return
	}
	logo, _, msg := s.formLogo(r, "item")
	if msg != "" {
		s.fail(w, r, ses, 400, msg)
		return
	}
	v := ""
	if logo > 0 {
		v = strconv.FormatInt(logo, 10)
	}
	if err := s.Store.EditItem(it.ID, map[string]string{"logo": v}); err != nil {
		s.fail(w, r, ses, 500, err.Error())
		return
	}
	s.Store.Audit(s.actor(ses), "item-edited", it.Name())
	redirect(w, r, "/systems"+flashParam("saved"))
}

// setTile adds or removes the tile of one item, as its Edit popup asks.
func (s *Server) setTile(id int64, on bool) {
	it, err := s.Store.Item(id)
	if err != nil {
		return
	}
	s.appsMu.Lock()
	defer s.appsMu.Unlock()
	tiles, err := s.Store.Tiles("app")
	if err != nil {
		return
	}
	has := slices.ContainsFunc(tiles, func(t store.Tile) bool { return t.Item == id })
	switch {
	case on && !has && it.URL() != "" && len(tiles) < maxApps:
		s.Store.SetItemTile(id, 1)
		s.Store.SaveTiles("app", append(tiles, tileFor(it, s.Store.NewTileID())))
	case !on:
		s.Store.SetItemTile(id, -1)
		if has {
			s.Store.SaveTiles("app", slices.DeleteFunc(tiles, func(t store.Tile) bool { return t.Item == id }))
		}
	}
}
