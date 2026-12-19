package web

import (
	"net/http"
	"regexp"
	"strings"
)

// Appearance is the look of the interface. It is stored as settings and applied by the server as
// attributes on <html>, because the content security policy allows no script and no inline style.
type Appearance struct {
	Theme   string // auto | light | dark
	Accent  string
	Density string // cozy | compact
	Brand   string // the name shown in the header and the tab title
}

var (
	themes    = []string{"auto", "light", "dark"}
	densities = []string{"cozy", "compact"}
	// Accent names map to colours in style.css. Keep them in step.
	accents  = []string{"blue", "violet", "teal", "green", "orange", "pink"}
	brandRe  = regexp.MustCompile(`^[A-Za-z0-9 ._()&'-]{1,30}$`)
	groupRe  = regexp.MustCompile(`^[A-Za-z0-9 ._()&'-]{0,24}$`)
	themeSym = map[string]string{"auto": "◐", "light": "☀", "dark": "☾"}
)

func oneOf(v string, list []string, def string) string {
	for _, x := range list {
		if v == x {
			return v
		}
	}
	return def
}

func (s *Server) appearance() Appearance {
	a := Appearance{
		Theme:   oneOf(s.Store.Setting("ui_theme", "auto"), themes, "auto"),
		Accent:  oneOf(s.Store.Setting("ui_accent", "blue"), accents, "blue"),
		Density: oneOf(s.Store.Setting("ui_density", "cozy"), densities, "cozy"),
		Brand:   s.Store.Setting("ui_title", "updmon"),
	}
	if !brandRe.MatchString(a.Brand) {
		a.Brand = "updmon"
	}
	return a
}

// nextTheme cycles auto, light, dark.
func nextTheme(cur string) string {
	for i, t := range themes {
		if t == cur {
			return themes[(i+1)%len(themes)]
		}
	}
	return "light"
}

// safeNext turns the page a form came from into a local path. Only paths the app itself serves
// are accepted, so the redirect can never leave the site.
func safeNext(p string) string {
	for _, n := range append(append([]navItem{}, nav...), menu...) {
		if p == n.Path {
			return p
		}
	}
	return "/"
}

// themeToggle is the header button: one click moves auto, light, dark round.
func (s *Server) themeToggle(w http.ResponseWriter, r *http.Request, ses *Sess) {
	cur := s.appearance().Theme
	s.Store.SetSetting("ui_theme", nextTheme(cur))
	redirect(w, r, safeNext(strings.TrimSpace(r.FormValue("next"))))
}
