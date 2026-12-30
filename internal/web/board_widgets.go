package web

import (
	"maps"
	"net/http"
	"slices"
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

func (s *Server) editBack(w http.ResponseWriter, r *http.Request) {
	redirect(w, r, "/?edit=1")
}

// showNew goes back to edit mode, where board.js scrolls to the widget that was just added.
func (s *Server) showNew(w http.ResponseWriter, r *http.Request, id int) {
	redirect(w, r, "/?edit=1&new=w"+strconv.Itoa(id))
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
		x.ID = s.nextWidgetID(ws)
		ws = append(ws, x)
	}
	s.saveWidgets(ws)
	s.Store.Audit(s.actor(ses), "widget-added", typ)
	s.showNew(w, r, ws[len(ws)-1].ID)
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
	if mine, ok := groupsOf(x); ok { // a group is in one Apps widget only: the one it was ticked in last
		for j := range ws {
			if his, ok := groupsOf(ws[j]); ok && j != i {
				ws[j].Opt["groups"], _ = jsonMarshal(slices.DeleteFunc(his, func(g string) bool { return slices.Contains(mine, g) }))
			}
		}
	}
	s.saveWidgets(ws)
	s.Store.Audit(s.actor(ses), "widget-settings", x.Type)
	s.editBack(w, r)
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
	cp.ID = s.nextWidgetID(ws)
	cp.Opt = map[string]string{}
	for k, v := range ws[i].Opt {
		cp.Opt[k] = v
	}
	delete(cp.Opt, "groups") // the same tiles twice would only confuse
	ws = append(ws, cp)
	s.saveWidgets(ws)
	s.Store.Audit(s.actor(ses), "widget-duplicated", cp.Type)
	s.showNew(w, r, cp.ID)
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
	places, key := s.savedPlaces(), "w"+strconv.Itoa(ws[i].ID)
	gone := places[key]
	delete(places, key)
	places = closeRows(places, gone)
	ws = append(ws[:i], ws[i+1:]...)
	s.saveWidgets(ws)
	s.savePlaces(places)
	s.Store.Audit(s.actor(ses), "widget-removed", typ)
	s.editBack(w, r)
}

// closeRows moves everything up over the rows that only the removed widget used.
func closeRows(places map[string]Place, gone Place) map[string]Place {
	out := maps.Clone(places)
	for y := gone.Y; y < gone.Y+gone.H; y++ {
		row, used := Place{0, y, boardCols, 1}, false
		for _, p := range places {
			used = used || p.hit(row)
		}
		if used {
			continue
		}
		for k, p := range places {
			if p.Y > y {
				q := out[k]
				q.Y--
				out[k] = q
			}
		}
	}
	return out
}

func (s *Server) presetApply(w http.ResponseWriter, r *http.Request, ses *Sess) {
	key := r.FormValue("preset")
	s.loadWidgets() // make sure the one-time migration ran before it is replaced
	var ws []Widget
	var places map[string]Place
	if p, ok := presetFor(key); ok {
		ws, places = p.build(s.nextWidgetID(s.loadWidgets()))
	} else if ws, places, ok = s.boardBefore(); !ok || key != "before" {
		s.fail(w, r, ses, 400, "Unknown preset.")
		return
	}
	s.saveWidgets(ws)
	s.savePlaces(places)
	s.Store.SetSetting("board_exact", "")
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
