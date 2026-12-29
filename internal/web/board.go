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
	TabTitle          string
	MobileCols        int
	Exact             bool   // the places were saved by hand: show them as they are, instead of filling each row
	Secondary         string // #rrggbb or "" for the theme default
	Radius            int    // -1 for the theme default
	Opacity           int    // card opacity, 30..100
	BgAttach, BgSize  string
	BgRepeat          string
	BgMode            string // none | gradient | picture
	BgBlur, BgDim     int    // pixels, percent
	StatusOff         bool
	View              string // groups (Homer-style headings) or grid (free placement)
	CSS               string // the person's own stylesheet, served from /board.css
	Logo, Favicon, Bg string // version stamp of the stored image, "" when none
}

const (
	boardCols       = 48 // small squares: a square is boardCols wide and one --row (style.css) high
	boardScale      = 4  // squares in one cell of the 12 column grid Lighthouse had before
	boardMaxRows    = 800
	boardMaxH       = 160
	boardMinW       = 4
	boardMinH       = 3
	boardMaxItems   = 400
	boardDefMobile  = 3
	boardMobileMax  = 6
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
		Exact:      st.Setting("board_exact", "") == "1",
		MobileCols: atoiIn(st.Setting("board_mcols", ""), 1, boardMobileMax, boardDefMobile),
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
	b.BgBlur, b.BgDim = atoiIn(st.Setting("board_bg_blur", ""), 0, bgMaxBlur, 0), atoiIn(st.Setting("board_bg_dim", ""), 0, bgMaxDim, 0)
	b.BgMode = "none"
	if b.Bg != "" { // before there was a choice, a picture that was uploaded was shown
		b.BgMode = "picture"
	}
	b.BgMode = oneOf(st.Setting("board_bg_mode", ""), bgModes, b.BgMode)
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
		v.Size = oneOf(v.Size, groupSizes, "")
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
	Key    string // w<id>
	Name   string
	Widget widgetView
	P      Place
	Edit   bool // the page is in edit mode: widgets show their controls
	Locked bool
}

func defaultSize(typ string) (int, int) {
	if d, ok := widgetDef(typ); ok {
		return d.W, d.H
	}
	return 12, 8
}

// fits says whether a place is inside the grid. A saved place smaller than a widget can be is made larger first.
func (p Place) fits() bool {
	return p.W >= 1 && p.H >= 1 && p.X >= 0 && p.Y >= 0 && p.X+p.W <= boardCols && p.H <= boardMaxH && p.Y+p.H <= boardMaxRows
}

func (p Place) hit(o Place) bool {
	return p.X < o.X+o.W && o.X < p.X+p.W && p.Y < o.Y+o.H && o.Y < p.Y+p.H
}

// layoutBoard gives every item a place. Saved places are kept when they fit the grid and do not
// overlap an earlier item; everything else goes in the first free spot, reading left to right. The table of all systems
// is always last, wherever it was put.
func layoutBoard(items []boardItem, saved map[string]Place) {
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
		if done[i] = items[i].Widget.Type == "syslist"; done[i] {
			_, items[i].P.H = defaultSize("syslist")
			continue
		}
		if !ok || !p.fits() {
			continue
		}
		p.W, p.H = max(p.W, boardMinW), max(p.H, boardMinH)
		if p.X = min(p.X, boardCols-p.W); !free(p) {
			continue
		}
		items[i].P, done[i] = p, true
		taken = append(taken, p)
	}
	for i := range items {
		if done[i] {
			continue
		}
		w, h := defaultSize(items[i].Widget.Type)
		placed := false
		for y := 0; y < boardMaxRows && !placed; y++ {
			for x := 0; x+w <= boardCols; x++ {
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
	bottom := 0
	for _, t := range taken {
		bottom = max(bottom, t.Y+t.H)
	}
	for i := range items {
		if items[i].Widget.Type == "syslist" {
			items[i].P = Place{0, bottom, boardCols, items[i].P.H}
		}
	}
}

func (s *Server) savedPlaces() map[string]Place {
	var m map[string]Place
	_ = json.Unmarshal([]byte(s.Store.Setting("board_layout", "{}")), &m)
	return m
}

// layoutItems lists every widget with its place, without fetching anything for them.
func (s *Server) layoutItems() []boardItem {
	var items []boardItem
	for _, w := range s.loadWidgets() {
		name := w.Title
		if name == "" {
			if d, ok := widgetDef(w.Type); ok {
				name = d.Label
			} else {
				name = w.Type
			}
		}
		items = append(items, boardItem{Key: "w" + strconv.Itoa(w.ID), Name: name, Widget: widgetView{Widget: w}})
	}
	if len(items) > boardMaxItems {
		items = items[:boardMaxItems]
	}
	layoutBoard(items, s.savedPlaces())
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].P.Y != items[j].P.Y {
			return items[i].P.Y < items[j].P.Y
		}
		return items[i].P.X < items[j].P.X
	})
	return items
}

// boardItems is layoutItems with the live widget contents filled in. A search shows only
// the matching apps.
func (s *Server) boardItems(cs []card, q string) []boardItem {
	items := s.layoutItems()
	views := map[int]widgetView{}
	wv, _ := s.widgetViews(cs, strings.TrimSpace(q))
	for _, v := range wv {
		views[v.ID] = v
	}
	out := items[:0]
	for _, it := range items {
		id, _ := strconv.Atoi(it.Key[1:])
		v, ok := views[id]
		if !ok {
			continue
		}
		it.Widget = v
		out = append(out, it)
	}
	return out
}

// parseLayoutForm reads the new places from the editor (JSON in "layout") or from the plain form
// (x_/y_/w_/h_ fields per item, counted from 1 for a person).
func parseLayoutForm(r *http.Request, items []boardItem) (map[string]Place, string) {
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
		if !p.fits() {
			return nil, "Every size and position must stay inside the grid (" + strconv.Itoa(boardCols) + " columns)."
		}
	}
	return out, ""
}

// ---- the stylesheet that carries the board's look and the places of its items

func (s *Server) boardCSS(w http.ResponseWriter, r *http.Request, ses *Sess) {
	b := s.board()
	var o strings.Builder
	fmt.Fprintf(&o, ".board{--cols:%d}\n", boardCols)
	ap := s.appearance()
	l, d := accentOf(ap.AccL, 0), accentOf(ap.AccD, 1)
	fmt.Fprintf(&o, "html:not([data-theme=dev]){--acc-l:%s;--acc-d:%s}\n", l, d) // Dev has its own two accents
	if hexRe.MatchString(ap.AccL) {
		fmt.Fprintf(&o, "html[data-theme=light]{--accfg:%[1]s}\n@media(prefers-color-scheme:light){html[data-theme=auto]{--accfg:%[1]s}}\n", inkOn(l))
	}
	if hexRe.MatchString(ap.AccD) {
		fmt.Fprintf(&o, "html[data-theme=dark]{--accfg:%[1]s}\n@media(prefers-color-scheme:dark){html[data-theme=auto]{--accfg:%[1]s}}\n", inkOn(d))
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
	switch {
	case b.BgMode == "gradient":
		o.WriteString("body::before{content:\"\";position:fixed;inset:0;z-index:-1;pointer-events:none;background:" + softGradient + "}\n")
	case b.BgMode == "picture" && b.Bg != "":
		pos := "position:fixed;inset:-" + strconv.Itoa(b.BgBlur) + "px" // past the edges, where a blur would show the page behind
		if b.BgAttach == "scroll" {
			o.WriteString("body{position:relative}\n")
			pos = "position:absolute;inset:0"
		}
		fmt.Fprintf(&o, "body::before{content:\"\";%s;z-index:-1;pointer-events:none;filter:blur(%dpx);background:linear-gradient(color-mix(in srgb,var(--bg) %[3]d%%,transparent),color-mix(in srgb,var(--bg) %[3]d%%,transparent)),url(/board/img/bg?v=%s) center top/%s %s}\n",
			pos, b.BgBlur, b.BgDim, b.Bg, b.BgSize, b.BgRepeat)
	}
	items := s.layoutItems()
	for _, it := range items {
		span := it.P.H
		if it.Widget.Type == "syslist" { // nothing is under it, so it is as high as its rows
			span = 1
		}
		fmt.Fprintf(&o, ".board>[data-i=%q]{--rh:%d;grid-column:%d/span %d;grid-row:%d/span %d}\n", it.Key, it.P.H, it.P.X+1, it.P.W, it.P.Y+1, span)
	}
	// a board that arranges itself: every row reaches both edges and its widgets share one height. Below 1000 pixels
	// (style.css says the same) a board placed by hand does this too, because its widgets would be too narrow.
	o.WriteString("@media(min-width:641px)" + map[bool]string{true: " and (max-width:999px)"}[b.Exact] + "{\n")
	fits := fitPlaces(items, boardCols)
	for _, it := range items {
		if f, ok := fits[it.Key]; ok {
			fmt.Fprintf(&o, ".board.fit>[data-i=%q]{--rh:%d;grid-column:%d/span %d;grid-row:auto}\n", it.Key, f.RH, f.X+1, f.W)
		}
	}
	o.WriteString("}\n")
	o.WriteString("@media(max-width:640px){.board{--cols:" + strconv.Itoa(b.MobileCols) + "}\n")
	for _, it := range items {
		w := min(b.MobileCols, (it.P.W+boardScale-1)/boardScale)
		fmt.Fprintf(&o, ".board>[data-i=%q]{--rh:%d;grid-column:auto/span %d;grid-row:auto}\n", it.Key, it.P.H, w)
	}
	o.WriteString("}\n")
	if b.CSS != "" {
		o.WriteString("/* your CSS */\n" + b.CSS + "\n")
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	io.WriteString(w, o.String())
}

// softGradient is the "soft gradient" background. The preview in Settings draws the same one from style.css.
const softGradient = "radial-gradient(70rem 40rem at 100% 0,color-mix(in srgb,var(--acc) 16%,transparent),transparent 70%),radial-gradient(60rem 40rem at 0 100%,color-mix(in srgb,var(--acc) 10%,transparent),transparent 70%)"

func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}
