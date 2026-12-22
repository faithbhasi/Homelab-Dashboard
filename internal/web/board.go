package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The board is the look and layout of the overview: titles, uploaded images, colours, corner radius,
// column counts, and where each app tile and widget sits on a grid. Everything is stored as settings
// ("board_*") and applied by serving /board.css, because the page allows no inline style. Uploaded
// images are saved in the data folder and served from this site, never linked from elsewhere.

type Board struct {
	TabTitle           string
	Cols, MobileCols   int
	Primary, Secondary string // #rrggbb or "" for the theme default
	Radius             int    // -1 for the theme default
	Opacity            int    // card opacity, 30..100
	BgAttach, BgSize   string
	BgRepeat           string
	StatusOff          bool
	View               string // groups (Homer-style headings) or grid (free placement)
	CSS                string // the person's own stylesheet, served from /board.css
	Logo, Favicon, Bg  string // version stamp of the stored image, "" when none
}

const (
	boardMaxCols    = 24
	boardMaxRows    = 200
	boardMaxItems   = 400
	boardDefCols    = 12
	boardDefMobile  = 3
	boardMobileMax  = 6
	boardMinCols    = 4
	boardMinOpacity = 30
)

var (
	hexRe       = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	bgAttaches  = []string{"fixed", "scroll"}
	bgSizes     = []string{"cover", "contain", "auto"}
	bgRepeats   = []string{"no-repeat", "repeat", "repeat-x", "repeat-y"}
	imageKinds  = map[string]int64{"logo": 512 << 10, "favicon": 256 << 10, "bg": 4 << 20}
	imageLabels = map[string]string{"logo": "logo", "favicon": "favicon", "bg": "background image"}
)

func atoiIn(v string, lo, hi, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < lo || n > hi {
		return def
	}
	return n
}

func (s *Server) board() Board {
	st := s.Store
	b := Board{
		TabTitle:   st.Setting("board_tab", ""),
		Cols:       atoiIn(st.Setting("board_cols", ""), boardMinCols, boardMaxCols, boardDefCols),
		MobileCols: atoiIn(st.Setting("board_mcols", ""), 1, boardMobileMax, boardDefMobile),
		Primary:    st.Setting("board_primary", ""),
		Secondary:  st.Setting("board_secondary", ""),
		Radius:     atoiIn(st.Setting("board_radius", ""), 0, 32, -1),
		Opacity:    atoiIn(st.Setting("board_opacity", ""), boardMinOpacity, 100, 100),
		BgAttach:   oneOf(st.Setting("board_bg_attach", "fixed"), bgAttaches, "fixed"),
		BgSize:     oneOf(st.Setting("board_bg_size", "cover"), bgSizes, "cover"),
		BgRepeat:   oneOf(st.Setting("board_bg_repeat", "no-repeat"), bgRepeats, "no-repeat"),
		StatusOff:  st.Setting("board_status_off", "") == "1",
		View:       oneOf(st.Setting("board_view", "groups"), []string{"groups", "grid"}, "groups"),
		CSS:        cleanCSS(st.Setting("board_css", "")),
		Logo:       s.imageStamp("logo"), Favicon: s.imageStamp("favicon"), Bg: s.imageStamp("bg"),
	}
	if !hexRe.MatchString(b.Primary) {
		b.Primary = ""
	}
	if !hexRe.MatchString(b.Secondary) {
		b.Secondary = ""
	}
	if !brandRe.MatchString(b.TabTitle) {
		b.TabTitle = ""
	}
	return b
}

// ---- groups and custom CSS

// groupCfg is how one group of apps is laid out: a fixed column count (0 = as many as fit) and a tile size.
type groupCfg struct {
	Cols int    `json:"cols"`
	Size string `json:"size"`
}

var groupSizes = []string{"s", "m", "l"}

func (s *Server) groupCfgs() map[string]groupCfg {
	m := map[string]groupCfg{}
	_ = json.Unmarshal([]byte(s.Store.Setting("board_groups", "{}")), &m)
	for k, v := range m {
		if v.Cols < 0 || v.Cols > 8 {
			v.Cols = 0
		}
		v.Size = oneOf(v.Size, groupSizes, "m")
		m[k] = v
	}
	return m
}

const maxCSS = 20 << 10

var (
	cssBlock  = regexp.MustCompile(`(?i)@import[^;\n]*;?|</?style|expression\s*\(|javascript:|<!--|-->`)
	cssRemote = regexp.MustCompile(`(?i)url\(\s*['"]?\s*(https?:)?//[^)]*\)`)
)

// cleanCSS keeps the person's stylesheet within what the page allows anyway: it is served as a file
// from this site, the policy blocks outside loads, and @import is dropped so it cannot try one.
func cleanCSS(v string) string {
	if len(v) > maxCSS {
		v = v[:maxCSS]
	}
	return strings.TrimSpace(cssRemote.ReplaceAllString(cssBlock.ReplaceAllString(v, ""), "none"))
}

// ---- uploaded images

func (s *Server) imageDir() string { return filepath.Join(s.DataDir, "board") }

// imageStamp is "<type>-<time>" when an image is stored, so a new upload changes the URL and the browser reloads it.
func (s *Server) imageStamp(kind string) string {
	v := s.Store.Setting("board_img_"+kind, "")
	if _, ok := imageKinds[kind]; !ok || v == "" {
		return ""
	}
	if _, err := os.Stat(filepath.Join(s.imageDir(), kind)); err != nil {
		return ""
	}
	return v
}

// sniffImage accepts PNG, JPEG, GIF, WebP and ICO only, checked by their first bytes and, where the
// standard library can, by decoding the header. SVG is refused: it can carry script.
func sniffImage(b []byte, kind string) (ctype string, err error) {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		ctype = "image/png"
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		ctype = "image/jpeg"
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		ctype = "image/gif"
	case len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		ctype = "image/webp"
	case kind == "favicon" && bytes.HasPrefix(b, []byte("\x00\x00\x01\x00")):
		ctype = "image/x-icon"
	default:
		return "", fmt.Errorf("that is not a PNG, JPEG, GIF or WebP image (SVG is not accepted)")
	}
	if ctype != "image/webp" && ctype != "image/x-icon" {
		cfg, _, derr := image.DecodeConfig(bytes.NewReader(b))
		if derr != nil || cfg.Width < 1 || cfg.Height < 1 {
			return "", fmt.Errorf("the image could not be read")
		}
		if cfg.Width > 8000 || cfg.Height > 8000 {
			return "", fmt.Errorf("the image is larger than 8000 pixels on a side")
		}
	}
	return ctype, nil
}

// saveImage stores an upload. The file is written whole and renamed into place.
func (s *Server) saveImage(kind string, data []byte) error {
	ctype, err := sniffImage(data, kind)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.imageDir(), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.imageDir(), kind+".tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(s.imageDir(), kind)); err != nil {
		return err
	}
	return s.Store.SetSetting("board_img_"+kind, strings.ReplaceAll(strings.TrimPrefix(ctype, "image/"), "x-icon", "ico")+"-"+strconv.FormatInt(time.Now().UnixNano(), 36))
}

func (s *Server) removeImage(kind string) {
	os.Remove(filepath.Join(s.imageDir(), kind))
	s.Store.SetSetting("board_img_"+kind, "")
}

var stampTypes = map[string]string{"png": "image/png", "jpeg": "image/jpeg", "gif": "image/gif", "webp": "image/webp", "ico": "image/x-icon"}

// serveImage sends a stored image to a signed-in browser.
func (s *Server) serveImage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	kind := r.PathValue("kind")
	stamp := s.imageStamp(kind)
	if stamp == "" {
		http.NotFound(w, r)
		return
	}
	typ, _, _ := strings.Cut(stamp, "-")
	f, err := os.Open(filepath.Join(s.imageDir(), kind))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", stampTypes[typ])
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	io.Copy(w, f)
}

// ---- the grid

type Place struct{ X, Y, W, H int }

type boardItem struct {
	Key    string // a<id> for an app, w<id> for a widget
	Kind   string // app or widget
	Name   string
	Tile   appTile
	Widget widgetView
	P      Place
	Edit   bool // the page is in edit mode: widgets show their controls
	Locked bool
}

func defaultSize(kind, typ string) (int, int) {
	if kind == "app" {
		return 1, 1
	}
	if d, ok := widgetDef(typ); ok {
		return d.W, d.H
	}
	return 3, 2
}

func (p Place) hit(o Place) bool {
	return p.X < o.X+o.W && o.X < p.X+p.W && p.Y < o.Y+o.H && o.Y < p.Y+p.H
}

// layoutBoard gives every item a place. Saved places are kept when they fit the grid and do not
// overlap an earlier item; everything else goes in the first free spot, reading left to right.
func layoutBoard(items []boardItem, saved map[string]Place, cols int) {
	var taken []Place
	free := func(p Place) bool {
		for _, t := range taken {
			if p.hit(t) {
				return false
			}
		}
		return true
	}
	done := make([]bool, len(items))
	for i := range items {
		p, ok := saved[items[i].Key]
		if mh := minRows(items[i].Kind, items[i].Widget.Type); ok && p.H < mh && p.H >= 1 {
			p.H = mh // a widget saved shorter than its content needs is made tall enough
		}
		if !ok || p.W < 1 || p.H < 1 || p.X < 0 || p.Y < 0 || p.W > cols || p.X+p.W > cols || p.H > 24 || p.Y+p.H > boardMaxRows || !free(p) {
			continue
		}
		items[i].P, done[i] = p, true
		taken = append(taken, p)
	}
	for i := range items {
		if done[i] {
			continue
		}
		w, h := defaultSize(items[i].Kind, items[i].Widget.Type)
		if w > cols {
			w = cols
		}
		placed := false
		for y := 0; y < boardMaxRows && !placed; y++ {
			for x := 0; x+w <= cols; x++ {
				if p := (Place{x, y, w, h}); free(p) {
					items[i].P = p
					taken = append(taken, p)
					placed = true
					break
				}
			}
		}
		if !placed { // a full grid: stack below everything
			items[i].P = Place{0, boardMaxRows, w, h}
		}
	}
}

func (s *Server) savedPlaces() map[string]Place {
	var m map[string]Place
	_ = json.Unmarshal([]byte(s.Store.Setting("board_layout", "{}")), &m)
	return m
}

// layoutItems lists every app and widget with its place, without fetching anything for them.
func (s *Server) layoutItems(b Board) []boardItem {
	var items []boardItem
	if s.appTilesOn() {
		for _, a := range s.loadApps() {
			items = append(items, boardItem{Key: "a" + strconv.Itoa(a.ID), Kind: "app", Name: a.Name, Tile: appTile{App: a}})
		}
	}
	for _, w := range s.loadWidgets() {
		name := w.Title
		if name == "" {
			if d, ok := widgetDef(w.Type); ok {
				name = d.Label
			} else {
				name = w.Type
			}
		}
		items = append(items, boardItem{Key: "w" + strconv.Itoa(w.ID), Kind: "widget", Name: name, Widget: widgetView{Widget: w}})
	}
	if len(items) > boardMaxItems {
		items = items[:boardMaxItems]
	}
	layoutBoard(items, s.savedPlaces(), b.Cols)
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].P.Y != items[j].P.Y {
			return items[i].P.Y < items[j].P.Y
		}
		return items[i].P.X < items[j].P.X
	})
	return items
}

// boardItemsFor is the grid items, or nothing in the grouped style, which draws its own.
func (s *Server) boardItemsFor(cs []card, q string, b Board) []boardItem {
	return s.boardItems(cs, q, b)
}

// boardItems is layoutItems with the live tile and widget contents filled in. A search shows
// only the matching apps.
func (s *Server) boardItems(cs []card, q string, b Board) []boardItem {
	items := s.layoutItems(b)
	tiles := map[int]appTile{}
	for _, g := range s.appTiles(cs, q) {
		for _, t := range g.Tiles {
			tiles[t.ID] = t
		}
	}
	views := map[int]widgetView{}
	wv, _ := s.widgetViewsQ(cs, strings.TrimSpace(q))
	for _, v := range wv {
		views[v.ID] = v
	}
	out := items[:0]
	for _, it := range items {
		id, _ := strconv.Atoi(it.Key[1:])
		if it.Kind == "app" {
			t, ok := tiles[id]
			if !ok {
				continue
			}
			it.Tile = t
		} else {
			v, ok := views[id]
			if !ok {
				continue
			}
			it.Widget = v
		}
		out = append(out, it)
	}
	return out
}

// parseLayoutForm reads the new places from the editor (JSON in "layout") or from the plain form
// (x_/y_/w_/h_ fields per item, counted from 1 for a person).
func parseLayoutForm(r *http.Request, items []boardItem, cols int) (map[string]Place, string) {
	out := map[string]Place{}
	if raw := r.FormValue("layout"); raw != "" {
		var in map[string]Place
		if len(raw) > 1<<17 || json.Unmarshal([]byte(raw), &in) != nil {
			return nil, "The layout could not be read."
		}
		for _, it := range items {
			if p, ok := in[it.Key]; ok {
				out[it.Key] = p
			}
		}
	} else {
		for _, it := range items {
			g := func(f string) int {
				n, _ := strconv.Atoi(strings.TrimSpace(r.FormValue(f + "_" + it.Key)))
				return n
			}
			p := Place{g("x") - 1, g("y") - 1, g("w"), g("h")}
			if p.W == 0 && p.H == 0 && g("x") == 0 {
				continue
			}
			out[it.Key] = p
		}
	}
	for _, p := range out {
		if p.W < 1 || p.H < 1 || p.X < 0 || p.Y < 0 || p.W > cols || p.X+p.W > cols || p.H > 24 || p.Y+p.H > boardMaxRows {
			return nil, "Every size and position must stay inside the grid (" + strconv.Itoa(cols) + " columns)."
		}
	}
	return out, ""
}

// ---- the stylesheet that carries the board's look and the places of its items

func (s *Server) boardCSS(w http.ResponseWriter, r *http.Request, ses *Sess) {
	b := s.board()
	var o strings.Builder
	fmt.Fprintf(&o, ".board{--cols:%d}\n", b.Cols)
	if b.Primary != "" {
		fmt.Fprintf(&o, ":root,html[data-accent]{--acc-l:%[1]s;--acc-d:%[1]s}\nhtml[data-theme]{--acc:%[1]s}\n", b.Primary)
	}
	if b.Secondary != "" {
		fmt.Fprintf(&o, ":root{--sec:%s}\n", b.Secondary)
	}
	if b.Radius >= 0 {
		fmt.Fprintf(&o, "html[data-corners][data-density][data-theme]{--r:%dpx}\nhtml[data-corners] .app .glyph{border-radius:%dpx}\n", b.Radius, b.Radius*2/3)
	}
	if b.Opacity < 100 {
		fmt.Fprintf(&o, ".card,.app,.tile{background:color-mix(in srgb,var(--card) %d%%,transparent)}\n", b.Opacity)
	}
	if b.Bg != "" {
		fmt.Fprintf(&o, "html body{background-image:url(/board/img/bg?v=%s);background-attachment:%s;background-size:%s;background-repeat:%s;background-position:center top}\n", b.Bg, b.BgAttach, b.BgSize, b.BgRepeat)
	}
	hues := map[int]bool{}
	for _, a := range s.loadApps() {
		if h := hue(a.Name); !hues[h] {
			hues[h] = true
			fmt.Fprintf(&o, ".hue%d{--h:%d}\n", h, h)
		}
	}
	items := s.layoutItems(b)
	for _, it := range items {
		hv := ""
		if it.Kind == "app" {
			hv = fmt.Sprintf("--h:%d;", hue(it.Name))
		}
		fmt.Fprintf(&o, ".board>[data-i=%q]{%s--rh:%d;grid-column:%d/span %d;grid-row:%d/span %d}\n", it.Key, hv, it.P.H, it.P.X+1, it.P.W, it.P.Y+1, it.P.H)
	}
	// outside edit mode every row reaches both edges and its widgets share one height
	o.WriteString("@media(min-width:641px){\n")
	fits := fitPlaces(items, b.Cols)
	for _, it := range items {
		if f, ok := fits[it.Key]; ok {
			fmt.Fprintf(&o, ".board.fit>[data-i=%q]{--rh:%d;grid-column:%d/span %d}\n", it.Key, f.RH, f.X+1, f.W)
		}
	}
	o.WriteString("}\n")
	o.WriteString("@media(max-width:640px){.board{--cols:" + strconv.Itoa(b.MobileCols) + "}\n")
	for _, it := range items {
		w := it.P.W
		if w > b.MobileCols {
			w = b.MobileCols
		}
		fmt.Fprintf(&o, ".board>[data-i=%q]{--rh:%d;grid-column:auto/span %d;grid-row:auto/span %d}\n", it.Key, it.P.H, w, it.P.H)
	}
	o.WriteString("}\n")
	if b.CSS != "" {
		o.WriteString("/* your CSS */\n" + b.CSS + "\n")
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	io.WriteString(w, o.String())
}

func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}
