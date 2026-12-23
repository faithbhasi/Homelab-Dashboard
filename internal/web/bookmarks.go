package web

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Bookmarks are plain links under group headings, for the sites you open but do not need a tile for.
// They are kept in the apps table and shown on the overview under the apps.

type Bookmark struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	URL   string `json:"url"`
	Group string `json:"group,omitempty"`
}

type bookmarkGroup struct {
	Name  string
	Links []Bookmark
}

func (s *Server) loadBookmarks() []Bookmark {
	ts, _ := s.Store.Tiles("bookmark")
	var out []Bookmark
	for _, t := range ts {
		var b Bookmark
		json.Unmarshal([]byte(t.Edited), &b)
		b.ID = t.ID
		out = append(out, b)
	}
	return out
}

func (s *Server) saveBookmarks(list []Bookmark) error {
	ts := make([]store.Tile, 0, len(list))
	top := 0
	for _, b := range list {
		top = max(top, b.ID)
	}
	seen := map[int]bool{}
	for _, b := range list {
		if b.ID <= 0 || seen[b.ID] { // an imported list can hold the same id twice
			top++
			b.ID = top
		}
		seen[b.ID] = true
		j, _ := json.Marshal(b)
		ts = append(ts, store.Tile{ID: b.ID, Edited: string(j)})
	}
	return s.Store.SaveTiles("bookmark", ts)
}

// bookmarkGroups lists the links that match q, in the order they were added, under their group.
func (s *Server) bookmarkGroups(q string) []bookmarkGroup {
	q = strings.ToLower(strings.TrimSpace(q))
	idx := map[string]int{}
	var out []bookmarkGroup
	for _, b := range s.loadBookmarks() {
		if q != "" && !strings.Contains(strings.ToLower(b.Name+" "+b.Group), q) {
			continue
		}
		g := orStr(b.Group, "Links")
		i, ok := idx[g]
		if !ok {
			i = len(out)
			idx[g] = i
			out = append(out, bookmarkGroup{Name: g})
		}
		out[i].Links = append(out[i].Links, b)
	}
	return out
}

func (s *Server) registerBookmarkRoutes() {
	s.mux.HandleFunc("GET /bookmarks", s.protected(s.bookmarksForm))
	s.mux.HandleFunc("POST /bookmarks", s.protected(s.bookmarksPost))
}

func (s *Server) bookmarksForm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.render(w, r, ses, "bookmarks", 200, map[string]any{"Title": "Bookmarks", "Marks": s.loadBookmarks(), "Flash": flashFrom(r)})
}

func (s *Server) bookmarksPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	marks := s.loadBookmarks()
	read := func(p string, b Bookmark) (Bookmark, string) {
		b.Name = clipRunes(r.FormValue("name_"+p), 40)
		b.Group = clipRunes(r.FormValue("group_"+p), 40)
		u, ok := validAppURL(r.FormValue("url_" + p))
		switch {
		case b.Name == "":
			return b, "Every bookmark needs a name."
		case !ok:
			return b, b.Name + ": the address must be an http or https link."
		}
		b.URL = u
		return b, ""
	}
	for i := range marks {
		p := strconv.Itoa(marks[i].ID)
		if _, sent := r.Form["name_"+p]; !sent {
			continue
		}
		b, msg := read(p, marks[i])
		if msg != "" {
			s.fail(w, r, ses, 400, msg)
			return
		}
		marks[i] = b
	}
	act := r.FormValue("act")
	if r.FormValue("name_new") != "" || r.FormValue("url_new") != "" {
		next := 1
		for _, b := range marks {
			if b.ID >= next {
				next = b.ID + 1
			}
		}
		b, msg := read("new", Bookmark{ID: next})
		if msg != "" {
			s.fail(w, r, ses, 400, msg)
			return
		}
		marks = append(marks, b)
	}
	if dir, ids, ok := strings.Cut(act, ":"); ok {
		id, _ := strconv.Atoi(ids)
		for i := range marks {
			if marks[i].ID != id {
				continue
			}
			switch dir {
			case "delete":
				marks = append(marks[:i], marks[i+1:]...)
			case "up":
				if i > 0 {
					marks[i], marks[i-1] = marks[i-1], marks[i]
				}
			case "down":
				if i+1 < len(marks) {
					marks[i], marks[i+1] = marks[i+1], marks[i]
				}
			}
			break
		}
	}
	if len(marks) > 300 {
		s.fail(w, r, ses, 400, "That is more than 300 bookmarks.")
		return
	}
	if err := s.saveBookmarks(marks); err != nil {
		s.fail(w, r, ses, 500, err.Error())
		return
	}
	s.Store.Audit(s.actor(ses), "bookmarks-edited", "")
	if act == "done" {
		redirect(w, r, "/")
		return
	}
	redirect(w, r, "/bookmarks"+flashParam("saved"))
}
