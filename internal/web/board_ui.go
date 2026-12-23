package web

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

func (s *Server) registerBoardRoutes() {
	s.mux.HandleFunc("GET /settings/appearance/look", s.protected(s.boardForm))
	s.mux.HandleFunc("POST /board", s.protectedMax(6<<20, s.boardPost))
	s.registerWidgetRoutes()
	s.mux.HandleFunc("GET /board/layout", s.protected(s.layoutForm))
	s.mux.HandleFunc("POST /board/layout", s.protected(s.layoutPost))
	s.mux.HandleFunc("GET /board/img/{kind}", s.protected(s.serveImage))
	s.mux.HandleFunc("GET /board.css", s.protected(s.boardCSS))
	s.mux.HandleFunc("GET /board/export", s.protected(s.layoutExport))
	s.mux.HandleFunc("POST /board/import", s.protectedMax(1<<20, s.layoutImport))
}

func (s *Server) boardForm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.renderBoard(w, r, ses, 200, "")
}

func (s *Server) renderBoard(w http.ResponseWriter, r *http.Request, ses *Sess, status int, errMsg string) {
	b := s.board()
	s.render(w, r, ses, "board", status, map[string]any{"Title": "Settings", "Tab": "appearance", "Sub": "look", "B": b,
		"Brand": s.appearance().Brand, "Attaches": bgAttaches, "Sizes": bgSizes, "Repeats": bgRepeats,
		"GroupList": s.groupList(), "PrimaryVal": orStr(b.Primary, "#2563eb"), "SecondaryVal": orStr(b.Secondary, "#7c3aed"),
		"Flash": flashFrom(r), "Err": errMsg})
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// readUpload returns the bytes of an uploaded file field, or nil when none was chosen.
func readUpload(r *http.Request, field string, max int64) ([]byte, error) {
	f, _, err := r.FormFile(field)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("the %s is larger than %d KB", imageLabels[field], max>>10)
	}
	return b, nil
}

func (s *Server) boardPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	bad := func(msg string) { s.renderBoard(w, r, ses, 400, msg) }
	title := strings.TrimSpace(r.FormValue("title"))
	tab := strings.TrimSpace(r.FormValue("tab"))
	if title == "" {
		title = "Lighthouse"
	}
	if !brandRe.MatchString(title) || (tab != "" && !brandRe.MatchString(tab)) {
		bad("Titles can be up to 30 letters, numbers, spaces or . _ ( ) & ' -")
		return
	}
	cols, mcols := atoiIn(r.FormValue("cols"), boardMinCols, boardMaxCols, 0), atoiIn(r.FormValue("mcols"), 1, boardMobileMax, 0)
	if cols == 0 || mcols == 0 {
		bad(fmt.Sprintf("Columns must be %d to %d on a computer and 1 to %d on a phone.", boardMinCols, boardMaxCols, boardMobileMax))
		return
	}
	colour := func(name string) (string, bool) {
		if r.FormValue(name+"_default") == "1" {
			return "", true
		}
		v := strings.TrimSpace(r.FormValue(name))
		if v == "" {
			return "", true
		}
		return strings.ToLower(v), hexRe.MatchString(v)
	}
	primary, ok1 := colour("primary")
	secondary, ok2 := colour("secondary")
	if !ok1 || !ok2 {
		bad("Colours must look like #2563eb.")
		return
	}
	radius := strings.TrimSpace(r.FormValue("radius"))
	if radius != "" && atoiIn(radius, 0, 32, -1) < 0 {
		bad("The corner radius is 0 to 32 pixels, or empty for the theme's own.")
		return
	}
	opacity := atoiIn(r.FormValue("opacity"), boardMinOpacity, 100, 0)
	if opacity == 0 {
		bad(fmt.Sprintf("Opacity is %d to 100 percent.", boardMinOpacity))
		return
	}
	attach, size, rep := oneOf(r.FormValue("bg_attach"), bgAttaches, ""), oneOf(r.FormValue("bg_size"), bgSizes, ""), oneOf(r.FormValue("bg_repeat"), bgRepeats, "")
	if attach == "" || size == "" || rep == "" {
		bad("Pick one of the listed background options.")
		return
	}
	// read every upload before anything is saved, so a bad file changes nothing
	up := map[string][]byte{}
	for kind, max := range imageKinds {
		b, err := readUpload(r, kind, max)
		if err != nil {
			bad(err.Error())
			return
		}
		if b != nil {
			if _, err := sniffImage(b, kind); err != nil {
				bad("The " + imageLabels[kind] + ": " + err.Error() + ".")
				return
			}
			up[kind] = b
		}
	}
	for kind, b := range up {
		if err := s.saveImage(kind, b); err != nil {
			s.fail(w, r, ses, 500, "Could not save the "+imageLabels[kind]+": "+err.Error())
			return
		}
	}
	for kind := range imageKinds {
		if r.FormValue("remove_"+kind) == "1" && up[kind] == nil {
			s.removeImage(kind)
		}
	}
	view := oneOf(r.FormValue("view"), []string{"groups", "grid"}, "groups")
	css := strings.ReplaceAll(r.FormValue("css"), "\r\n", "\n")
	if len(css) > maxCSS {
		bad(fmt.Sprintf("The custom CSS is limited to %d KB.", maxCSS>>10))
		return
	}
	gcfg := map[string]groupCfg{}
	for i := 0; i < 60; i++ {
		n := clipRunes(r.FormValue("gname_"+strconv.Itoa(i)), 40)
		if n == "" {
			continue
		}
		gcfg[n] = groupCfg{Cols: atoiIn(r.FormValue("gcols_"+strconv.Itoa(i)), 0, 8, 0), Size: oneOf(r.FormValue("gsize_"+strconv.Itoa(i)), groupSizes, "m")}
	}
	st := s.Store
	gj, _ := jsonMarshal(gcfg)
	st.SetSetting("board_view", view)
	st.SetSetting("board_css", css)
	st.SetSetting("board_groups", gj)
	st.SetSetting("ui_title", title)
	st.SetSetting("board_tab", tab)
	st.SetSetting("board_cols", strconv.Itoa(cols))
	st.SetSetting("board_mcols", strconv.Itoa(mcols))
	st.SetSetting("board_primary", primary)
	st.SetSetting("board_secondary", secondary)
	st.SetSetting("board_radius", radius)
	st.SetSetting("board_opacity", strconv.Itoa(opacity))
	st.SetSetting("board_bg_attach", attach)
	st.SetSetting("board_bg_size", size)
	st.SetSetting("board_bg_repeat", rep)
	off := ""
	if r.FormValue("status_off") == "1" {
		off = "1"
	}
	st.SetSetting("board_status_off", off)
	st.Audit(s.actor(ses), "board-settings", "")
	redirect(w, r, "/settings/appearance/look"+flashParam("saved"))
}

// ---- layout

func (s *Server) layoutForm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	b := s.board()
	s.render(w, r, ses, "board_layout", 200, map[string]any{"Title": "Layout grid", "B": b,
		"Items": s.layoutItems(b), "Flash": flashFrom(r), "Err": r.URL.Query().Get("e")})
}

func (s *Server) layoutPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if s.boardLocked() {
		s.fail(w, r, ses, 403, "The layout is locked. Unlock it in edit mode first.")
		return
	}
	if r.FormValue("reset") == "1" {
		s.Store.SetSetting("board_layout", "{}")
		s.Store.Audit(s.actor(ses), "board-layout-reset", "")
		redirect(w, r, "/"+flashParam("saved"))
		return
	}
	if code, msg := s.commitLayout(r, s.actor(ses)); msg != "" {
		s.fail(w, r, ses, code, msg)
		return
	}
	redirect(w, r, "/"+flashParam("saved"))
}

// savePending keeps moves and resizes that were made in edit mode but not saved yet. board.js adds them
// to every other form on the edit page as a "layout" field, so adding, removing or changing a widget
// no longer throws away the drag that came before it. It returns false after answering with an error.
func (s *Server) savePending(w http.ResponseWriter, r *http.Request, ses *Sess) bool {
	if r.FormValue("layout") == "" || s.boardLocked() {
		return true
	}
	if code, msg := s.commitLayout(r, s.actor(ses)); msg != "" {
		s.fail(w, r, ses, code, msg)
		return false
	}
	return true
}

// commitLayout saves the places in the "layout" JSON (or the plain form fields) of a request. It returns an
// HTTP status and message when the request cannot be saved.
func (s *Server) commitLayout(r *http.Request, actor string) (int, string) {
	b := s.board()
	items := s.layoutItems(b)
	places, msg := parseLayoutForm(r, items, b.Cols)
	if msg != "" {
		return 400, msg
	}
	// two items on the same cell would hide one, so the later one is placed in the next free spot
	merged := map[string]Place{}
	for _, it := range items {
		if p, ok := places[it.Key]; ok {
			merged[it.Key] = p
		} else {
			merged[it.Key] = it.P
		}
	}
	probe := make([]boardItem, len(items))
	copy(probe, items)
	layoutBoard(probe, merged, b.Cols)
	final := map[string]Place{}
	for _, it := range probe {
		final[it.Key] = it.P
	}
	buf, _ := jsonMarshal(final)
	if err := s.Store.SetSetting("board_layout", buf); err != nil {
		return 500, err.Error()
	}
	s.Store.Audit(actor, "board-layout", "")
	return 0, ""
}

type groupRow struct {
	I    int
	Name string
	Cols int
	Size string
}

// groupList is every group name in use, with its saved layout, for the board settings form.
func (s *Server) groupList() []groupRow {
	cfg := s.groupCfgs()
	seen := map[string]bool{}
	var out []groupRow
	for _, a := range s.loadApps() {
		g := a.Group
		if g == "" {
			g = "Apps"
		}
		if seen[g] {
			continue
		}
		seen[g] = true
		c := cfg[g]
		out = append(out, groupRow{I: len(out), Name: g, Cols: c.Cols, Size: orStr(c.Size, "m")})
	}
	return out
}

// readUpload2 is readUpload for a file that is not an image.
func readUpload2(r *http.Request, field string, max int64) ([]byte, error) {
	f, _, err := r.FormFile(field)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("the file is larger than %d KB", max>>10)
	}
	return b, nil
}
