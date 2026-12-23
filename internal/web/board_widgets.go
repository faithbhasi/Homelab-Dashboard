package web

import (
	"net/http"
	"strconv"
	"strings"
)

// Editing the board without a script: every control here is a plain form post. Dragging and resizing is
// the only part that uses (the same-origin) board.js, and it saves through /board/layout.

func (s *Server) registerWidgetRoutes() {
	s.mux.HandleFunc("POST /board/add", s.protected(s.widgetAdd))
	s.mux.HandleFunc("POST /board/preset", s.protected(s.presetApply))
	s.mux.HandleFunc("POST /board/lock", s.protected(s.lockToggle))
	s.mux.HandleFunc("POST /board/widget/{id}", s.protected(s.widgetSettings))
	s.mux.HandleFunc("POST /board/widget/{id}/duplicate", s.protected(s.widgetDuplicate))
	s.mux.HandleFunc("POST /board/widget/{id}/remove", s.protected(s.widgetRemove))
}

var sizeSet = []struct{ Key, Label string }{{"s", "S"}, {"m", "M"}, {"l", "L"}, {"full", "Full width"}}

// sizeFor turns a size preset into a width and height for a widget type.
func sizeFor(typ, preset string, cols int) (int, int) {
	w, h := defaultSize(typ)
	switch preset {
	case "s":
		w, h = max(2, w/2), max(1, h*2/3)
	case "l":
		w, h = min(cols, w*3/2), h+h/2+1
	case "full":
		w = cols
	}
	if w > cols {
		w = cols
	}
	return w, max(h, minRows(typ))
}

func (s *Server) editBack(w http.ResponseWriter, r *http.Request) {
	redirect(w, r, "/?edit=1")
}

func (s *Server) sysSet() map[int64]bool {
	m := map[int64]bool{}
	for _, o := range s.sysOptions() {
		m[o.ID] = true
	}
	return m
}

func (s *Server) widgetAdd(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if !s.savePending(w, r, ses) {
		return
	}
	typ := r.FormValue("type")
	def, ok := widgetDef(typ)
	if !ok {
		s.fail(w, r, ses, 400, "Unknown widget type.")
		return
	}
	ws := s.loadWidgets()
	var add []Widget
	if typ == "systile" { // one tile for each system that has none yet
		have := map[string]bool{}
		for _, x := range ws {
			if x.Type == "systile" {
				have[x.Opt["sys"]] = true
			}
		}
		for _, o := range s.sysOptions() {
			if id := strconv.FormatInt(o.ID, 10); !have[id] {
				add = append(add, Widget{Type: typ, Opt: map[string]string{"sys": id}})
			}
		}
	} else {
		if !def.Multi {
			for _, x := range ws {
				if x.Type == typ {
					redirect(w, r, "/?edit=1")
					return
				}
			}
		}
		add = append(add, Widget{Type: typ, Opt: map[string]string{}})
	}
	if len(ws)+len(add) > maxWidgets {
		s.fail(w, r, ses, 400, "That is more than "+strconv.Itoa(maxWidgets)+" widgets.")
		return
	}
	for _, x := range add {
		x.ID = nextWidgetID(ws)
		ws = append(ws, x)
	}
	s.saveWidgets(ws)
	s.Store.Audit(s.actor(ses), "widget-added", typ)
	s.editBack(w, r)
}

func (s *Server) findWidget(r *http.Request) (ws []Widget, i int) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	ws = s.loadWidgets()
	for i := range ws {
		if ws[i].ID == id {
			return ws, i
		}
	}
	return ws, -1
}

func (s *Server) widgetSettings(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if !s.savePending(w, r, ses) {
		return
	}
	ws, i := s.findWidget(r)
	if i < 0 {
		s.fail(w, r, ses, 404, "That widget is gone.")
		return
	}
	p := strconv.Itoa(ws[i].ID)
	x, msg := readWidgetForm(r, p, ws[i], s.sysSet())
	if msg != "" {
		s.fail(w, r, ses, 400, msg)
		return
	}
	ws[i] = x
	s.saveWidgets(ws)
	if sz := r.FormValue("size"); oneOf(sz, []string{"s", "m", "l", "full"}, "") != "" {
		b := s.board()
		key := "w" + p
		places := s.savedPlaces()
		cur, ok := places[key]
		if !ok { // never moved: start from where the grid put it
			for _, it := range s.layoutItems(b) {
				if it.Key == key {
					cur = it.P
				}
			}
		}
		pw, ph := sizeFor(x.Type, sz, b.Cols)
		places[key] = Place{min(cur.X, b.Cols-pw), cur.Y, pw, ph}
		s.savePlaces(s.settle(places, key, b))
	}
	s.Store.Audit(s.actor(ses), "widget-settings", x.Type)
	s.editBack(w, r)
}

// settle keeps places valid after one changed: layoutBoard drops any that now overlap an earlier one, and
// they fall to the first free spot.
func (s *Server) settle(places map[string]Place, first string, b Board) map[string]Place {
	items := s.layoutItems(b)
	// the one just resized wins its spot, so put it first
	for i := range items {
		if items[i].Key == first {
			items[0], items[i] = items[i], items[0]
		}
	}
	layoutBoard(items, places, b.Cols)
	out := map[string]Place{}
	for _, it := range items {
		out[it.Key] = it.P
	}
	return out
}

func (s *Server) widgetDuplicate(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if !s.savePending(w, r, ses) {
		return
	}
	ws, i := s.findWidget(r)
	if i < 0 {
		s.fail(w, r, ses, 404, "That widget is gone.")
		return
	}
	if len(ws) >= maxWidgets {
		s.fail(w, r, ses, 400, "That is more than "+strconv.Itoa(maxWidgets)+" widgets.")
		return
	}
	if d, ok := widgetDef(ws[i].Type); ok && !d.Multi && !d.Sys { // one of a kind (and not limitable to a system): a second copy would only repeat it
		s.fail(w, r, ses, 400, "There can only be one "+d.Label+" widget.")
		return
	}
	cp := ws[i]
	cp.ID = nextWidgetID(ws)
	cp.Opt = map[string]string{}
	for k, v := range ws[i].Opt {
		cp.Opt[k] = v
	}
	ws = append(ws, cp)
	s.saveWidgets(ws)
	s.Store.Audit(s.actor(ses), "widget-duplicated", cp.Type)
	s.editBack(w, r)
}

func (s *Server) widgetRemove(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if !s.savePending(w, r, ses) {
		return
	}
	ws, i := s.findWidget(r)
	if i < 0 {
		s.fail(w, r, ses, 404, "That widget is gone.")
		return
	}
	typ := ws[i].Type
	places := s.savedPlaces()
	delete(places, "w"+strconv.Itoa(ws[i].ID))
	ws = append(ws[:i], ws[i+1:]...)
	s.saveWidgets(ws)
	s.savePlaces(places)
	s.Store.Audit(s.actor(ses), "widget-removed", typ)
	s.editBack(w, r)
}

func (s *Server) presetApply(w http.ResponseWriter, r *http.Request, ses *Sess) {
	key := r.FormValue("preset")
	s.loadWidgets() // make sure the one-time migration ran before it is replaced
	var ws []Widget
	var places map[string]Place
	if p, ok := presetFor(key); ok {
		ws, places = p.build(s.board().Cols)
	} else if ws, places, ok = s.boardBefore(); !ok || key != "before" {
		s.fail(w, r, ses, 400, "Unknown preset.")
		return
	}
	s.saveWidgets(ws)
	s.savePlaces(places)
	s.Store.Audit(s.actor(ses), "board-preset", key)
	s.editBack(w, r)
}

func (s *Server) lockToggle(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if !s.savePending(w, r, ses) {
		return
	}
	v := "1"
	if s.boardLocked() {
		v = ""
	}
	s.Store.SetSetting("board_lock", v)
	redirect(w, r, safeNext(strings.TrimSpace(r.FormValue("next"))))
}
