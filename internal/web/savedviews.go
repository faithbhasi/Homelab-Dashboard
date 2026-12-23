package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Saved views: a name for a page plus its filters, kept on the server so every device has them. A view is only a
// link (a page and a query string), so nothing here can run anything. They show as chips on the Automation page
// and in the search menu.

type savedView struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Query string `json:"query"`
}

func (v savedView) URL() string {
	if v.Query == "" {
		return v.Path
	}
	return v.Path + "?" + v.Query
}

const maxSavedViews = 24

var viewPaths = map[string]bool{"/automation": true}

func (s *Server) loadViews() []savedView {
	var vs []savedView
	_ = json.Unmarshal([]byte(s.Store.Setting("saved_views", "[]")), &vs)
	return slices.DeleteFunc(vs, func(v savedView) bool { return !viewPaths[v.Path] })
}

func (s *Server) saveViews(vs []savedView) {
	b, _ := json.Marshal(vs)
	s.Store.SetSetting("saved_views", string(b))
}

// viewsFor are the saved views of one page.
func (s *Server) viewsFor(path string) []savedView {
	var out []savedView
	for _, v := range s.loadViews() {
		if v.Path == path {
			out = append(out, v)
		}
	}
	return out
}

func (s *Server) registerViewRoutes() {
	s.mux.HandleFunc("POST /views/save", s.protected(s.viewSave))
	s.mux.HandleFunc("POST /views/delete", s.protected(s.viewDelete))
}

func (s *Server) viewSave(w http.ResponseWriter, r *http.Request, ses *Sess) {
	name, path, q := clean(r.FormValue("name"), 40), r.FormValue("path"), strings.TrimPrefix(strings.TrimSpace(r.FormValue("query")), "?")
	if !nameRe.MatchString(name) || !viewPaths[path] || len(q) > 400 {
		s.fail(w, r, ses, 400, "Give the view a short name (letters, numbers, spaces and . _ ( ) -).")
		return
	}
	if _, err := url.ParseQuery(q); err != nil {
		s.fail(w, r, ses, 400, "That view's filters are not valid.")
		return
	}
	// the Overview and Systems views never carry the page's own flash or edit parameters
	vals, _ := url.ParseQuery(q)
	vals.Del("m")
	vals.Del("edit")
	q = vals.Encode()
	vs := s.loadViews()
	for i, v := range vs {
		if v.Name == name && v.Path == path { // saving again under the same name replaces it
			vs[i].Query = q
			s.saveViews(vs)
			redirect(w, r, savedViewTarget(path, q))
			return
		}
	}
	if len(vs) >= maxSavedViews {
		s.fail(w, r, ses, 400, "That is the most saved views. Remove one first.")
		return
	}
	s.saveViews(append(vs, savedView{Name: name, Path: path, Query: q}))
	s.Store.Audit(s.actor(ses), "view-saved", name)
	redirect(w, r, savedViewTarget(path, q))
}

func savedViewTarget(path, q string) string {
	if q == "" {
		return path
	}
	return path + "?" + q
}

func (s *Server) viewDelete(w http.ResponseWriter, r *http.Request, ses *Sess) {
	name, path := r.FormValue("name"), r.FormValue("path")
	var keep []savedView
	for _, v := range s.loadViews() {
		if !(v.Name == name && v.Path == path) {
			keep = append(keep, v)
		}
	}
	s.saveViews(keep)
	next := "/"
	if viewPaths[path] {
		next = path
	}
	redirect(w, r, next)
}
