package web

import (
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Logos for app tiles: an uploaded or pasted image (stored in the database), one of a small built-in set of
// icons, or, when neither is chosen, the first letter of the name.

const maxLogoBytes = 512 << 10

// builtinIcons are drawn inline as SVG, so they need no file and follow the text colour of the theme. The
// markup is fixed here and never built from input.
var builtinIcons = []struct{ Key, Label, Body string }{
	{"home", "Home", `<path d="M3 11 12 3l9 8"/><path d="M5 10v10h14V10"/>`},
	{"server", "Server", `<rect x="3" y="4" width="18" height="6" rx="1.5"/><rect x="3" y="14" width="18" height="6" rx="1.5"/><path d="M7 7h.01M7 17h.01"/>`},
	{"film", "Media", `<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M8 4v16M16 4v16M3 9h5M16 9h5M3 15h5M16 15h5"/>`},
	{"music", "Music", `<path d="M9 18V5l11-2v13"/><circle cx="6" cy="18" r="3"/><circle cx="17" cy="16" r="3"/>`},
	{"shield", "Security", `<path d="M12 3 4 6v6c0 5 3.5 8 8 9 4.5-1 8-4 8-9V6z"/>`},
	{"cloud", "Cloud", `<path d="M7 18a4 4 0 0 1-.5-8A6 6 0 0 1 18 9a4.5 4.5 0 0 1 0 9z"/>`},
	{"database", "Database", `<ellipse cx="12" cy="6" rx="8" ry="3"/><path d="M4 6v12c0 1.7 3.6 3 8 3s8-1.3 8-3V6M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3"/>`},
	{"globe", "Web", `<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c3 3 3 15 0 18M12 3c-3 3-3 15 0 18"/>`},
	{"camera", "Camera", `<path d="M4 8h3l2-3h6l2 3h3v11H4z"/><circle cx="12" cy="13" r="3.5"/>`},
	{"book", "Books", `<path d="M5 4h11a3 3 0 0 1 3 3v13H8a3 3 0 0 1-3-3z"/><path d="M5 17a3 3 0 0 1 3-3h11"/>`},
	{"cog", "Settings", `<circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3M5 5l2 2M17 17l2 2M19 5l-2 2M7 17l-2 2"/>`},
	{"mail", "Mail", `<rect x="3" y="5" width="18" height="14" rx="2"/><path d="m3 7 9 6 9-6"/>`},
	{"chart", "Metrics", `<path d="M4 20V4M4 20h16"/><path d="m8 15 4-5 3 3 5-7"/>`},
	{"terminal", "Terminal", `<rect x="3" y="4" width="18" height="16" rx="2"/><path d="m7 9 3 3-3 3M13 15h4"/>`},
	{"lock", "Passwords", `<rect x="5" y="11" width="14" height="9" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/>`},
	{"download", "Downloads", `<path d="M12 4v11M7 11l5 5 5-5M5 20h14"/>`},
}

func builtinIcon(key string) (template.HTML, bool) {
	for _, i := range builtinIcons {
		if i.Key == key {
			return template.HTML(`<svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">` + i.Body + `</svg>`), true
		}
	}
	return "", false
}

func (s *Server) registerLogoRoutes() {
	s.mux.HandleFunc("GET /logos/{id}", s.protected(s.logoGet))
	s.mux.HandleFunc("POST /logos", s.protectedMax(maxLogoBytes+(64<<10), s.logoAdd))
	s.mux.HandleFunc("POST /logos/{id}/delete", s.protected(s.logoDelete))
}

func (s *Server) logoGet(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	l, err := s.Store.Logo(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", l.Mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Write(l.Data)
}

func wantsJSON(r *http.Request) bool {
	return r.Header.Get("X-Requested-With") == "lh" || strings.Contains(r.Header.Get("Accept"), "application/json")
}

// storeLogoFile reads, checks and stores one picture. The message is for the person and is empty on success.
func (s *Server) storeLogoFile(f io.Reader, filename string) (int64, string) {
	b, err := io.ReadAll(io.LimitReader(f, maxLogoBytes+1))
	if err != nil || len(b) > maxLogoBytes {
		return 0, fmt.Sprintf("That picture is bigger than %d KB. Use a smaller one.", maxLogoBytes>>10)
	}
	mime, err := sniffImage(b, "logo")
	if err != nil {
		return 0, "That is not a PNG, JPEG, GIF or WebP picture."
	}
	name := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	if name == "" || name == "." || name == "image" || name == "blob" || name == "pasted" {
		name = "picture " + time.Now().Format("2006-01-02 15:04")
	}
	id, err := s.Store.AddLogo(clipRunes(name, 40), mime, b)
	if err != nil {
		return 0, err.Error()
	}
	return id, ""
}

// formLogo reads what a Logo control sent: a picture stored before, a built-in icon, or a new file.
func (s *Server) formLogo(r *http.Request, p string) (logo int64, builtin, msg string) {
	switch v := r.FormValue("logo_" + p); {
	case strings.HasPrefix(v, "l:"):
		if id, _ := strconv.ParseInt(v[2:], 10, 64); id > 0 {
			if _, err := s.Store.Logo(id); err == nil {
				logo = id
			}
		}
	case strings.HasPrefix(v, "i:"):
		if _, ok := builtinIcon(v[2:]); ok {
			builtin = v[2:]
		}
	}
	if f, hdr, err := r.FormFile("file_" + p); err == nil {
		defer f.Close()
		logo, msg = s.storeLogoFile(f, hdr.Filename)
		builtin = ""
	}
	return logo, builtin, msg
}

func (s *Server) logoAdd(w http.ResponseWriter, r *http.Request, ses *Sess) {
	fail := func(code int, msg string) {
		if wantsJSON(r) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			json.NewEncoder(w).Encode(map[string]string{"error": msg})
			return
		}
		s.fail(w, r, ses, code, msg)
	}
	if c, m := s.act(r, ses); c != 0 {
		fail(c, m)
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		fail(400, "Choose an image file, or paste one.")
		return
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxLogoBytes+1))
	if err != nil || len(b) > maxLogoBytes {
		fail(400, fmt.Sprintf("The image is larger than %d KB.", maxLogoBytes>>10))
		return
	}
	mime, err := sniffImage(b, "logo")
	if err != nil {
		fail(400, "That is not a PNG, JPEG, GIF or WebP image.")
		return
	}
	name := strings.TrimSuffix(filepath.Base(hdr.Filename), filepath.Ext(hdr.Filename))
	if name == "" || name == "." || name == "image" || name == "blob" {
		name = "pasted " + time.Now().Format("2006-01-02 15:04")
	}
	name = clipRunes(name, 40)
	id, err := s.Store.AddLogo(name, mime, b)
	if err != nil {
		fail(400, err.Error())
		return
	}
	s.Store.Audit(s.actor(ses), "logo-added", name)
	if wantsJSON(r) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id": id, "name": name})
		return
	}
	redirect(w, r, "/apps"+flashParam("logo-added"))
}

func (s *Server) logoDelete(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if c, m := s.act(r, ses); c != 0 {
		s.fail(w, r, ses, c, m)
		return
	}
	s.Store.DeleteLogo(id)
	s.appsMu.Lock()
	defer s.appsMu.Unlock()
	apps := s.loadApps()
	for i := range apps {
		if apps[i].Logo == id {
			apps[i].Logo = 0
		}
	}
	s.saveApps(apps)
	s.Store.Audit(s.actor(ses), "logo-removed", strconv.FormatInt(id, 10))
	redirect(w, r, "/apps"+flashParam("logo-removed"))
}

// logoCtl is the data of one Logo control: who it is for and what it shows now. from is the logo of the system an app
// belongs to, which it shows while it has none of its own.
func logoCtl(p, name string, logo int64, builtin, icon string, from int64) map[string]any {
	show := logo
	if logo == 0 && builtin == "" && icon == "" {
		show = from
	}
	return map[string]any{"P": p, "Name": name, "Logo": logo, "Builtin": builtin, "Icon": icon, "From": from, "Show": show}
}
