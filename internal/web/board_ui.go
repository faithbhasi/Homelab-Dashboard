package web

import (
	"fmt"
	"io"
	"net/http"
)

func (s *Server) registerBoardRoutes() {
	s.mux.HandleFunc("GET /settings/appearance", s.protected(s.lookPage))
	s.mux.HandleFunc("POST /settings/appearance", s.protectedMax(6<<20, s.lookPost))
	s.registerWidgetRoutes()
	s.mux.HandleFunc("GET /board/layout", s.protected(s.layoutForm))
	s.mux.HandleFunc("POST /board/layout", s.protected(s.layoutPost))
	s.mux.HandleFunc("GET /board/img/{kind}", s.protected(s.serveImage))
	s.mux.HandleFunc("GET /board.css", s.protected(s.boardCSS))
	s.mux.HandleFunc("GET /board/export", s.protected(s.layoutExport))
	s.mux.HandleFunc("POST /board/import", s.protectedMax(1<<20, s.layoutImport))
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

// ---- layout

func (s *Server) layoutForm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.render(w, r, ses, "board_layout", 200, map[string]any{"Title": "Layout grid", "Cols": boardCols, "MaxRows": boardMaxRows, "MaxH": boardMaxH,
		"Items": s.layoutItems(), "Flash": flashFrom(r), "Err": r.URL.Query().Get("e")})
}

func (s *Server) layoutPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if s.boardLocked() {
		s.fail(w, r, ses, 403, "The layout is locked. Unlock it in edit mode first.")
		return
	}
	if r.FormValue("reset") == "1" {
		s.savePlaces(map[string]Place{})
		s.Store.SetSetting("board_exact", "")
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
	items := s.layoutItems()
	places, msg := parseLayoutForm(r, items)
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
	layoutBoard(probe, merged)
	final := map[string]Place{}
	for _, it := range probe {
		final[it.Key] = it.P
	}
	buf, _ := jsonMarshal(final)
	if err := s.Store.SetSetting("board_layout", buf); err != nil {
		return 500, err.Error()
	}
	s.Store.SetSetting("board_exact", "1")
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
		out = append(out, groupRow{I: len(out), Name: g, Cols: c.Cols, Size: c.Size})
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
