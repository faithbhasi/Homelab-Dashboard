package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Appearance is the look of the interface. It is stored as settings and applied by the server as
// attributes on <html>, because the content security policy allows no script and no inline style.
type Appearance struct {
	Theme    string // auto | light | dark
	Accent   string
	Density  string // cozy | compact
	Brand    string // the name shown in the header and the tab title
	Size     string // normal | large (text size)
	Corners  string // round | square
	Nav      string // full (icons and names) | rail (icons only)
	NavHover bool   // in rail mode, expand while hovered or focused
}

var (
	themes    = []string{"auto", "light", "dark"}
	densities = []string{"cozy", "compact"}
	sizes     = []string{"normal", "large"}
	cornerSet = []string{"round", "square"}
	navModes  = []string{"full", "rail"}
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
		Theme:    oneOf(s.Store.Setting("ui_theme", "auto"), themes, "auto"),
		Accent:   oneOf(s.Store.Setting("ui_accent", "blue"), accents, "blue"),
		Density:  oneOf(s.Store.Setting("ui_density", "cozy"), densities, "cozy"),
		Brand:    s.Store.Setting("ui_title", "Lighthouse"),
		Size:     oneOf(s.Store.Setting("ui_size", "normal"), sizes, "normal"),
		Corners:  oneOf(s.Store.Setting("ui_corners", "round"), cornerSet, "round"),
		Nav:      oneOf(s.Store.Setting("ui_nav", "full"), navModes, "full"),
		NavHover: s.Store.Setting("ui_nav_hover", "0") == "1",
	}
	if !brandRe.MatchString(a.Brand) {
		a.Brand = "Lighthouse"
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

// safeNext turns the page a form came from into a local path with its query. Anything that is not a
// plain "/path?query" on this site (another host, a scheme, "//", a backslash, control characters)
// becomes "/", so the redirect can never leave the site.
func safeNext(p string) string {
	if len(p) < 1 || len(p) > 300 || p[0] != '/' || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\") {
		return "/"
	}
	for _, c := range p {
		if c < 0x20 || c == 0x7f {
			return "/"
		}
	}
	u, err := url.Parse(p)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return "/"
	}
	return u.RequestURI()
}

// themeToggle is the header button: one click moves auto, light, dark round.
func (s *Server) themeToggle(w http.ResponseWriter, r *http.Request, ses *Sess) {
	cur := s.appearance().Theme
	s.Store.SetSetting("ui_theme", nextTheme(cur))
	redirect(w, r, safeNext(strings.TrimSpace(r.FormValue("next"))))
}

// navToggle is the button at the bottom of the rail: it switches between icons with names and icons only.
// The choice is stored on the server, like the theme, so it is the same on every device and the page
// is drawn the right way on first paint.
func (s *Server) navToggle(w http.ResponseWriter, r *http.Request, ses *Sess) {
	next := "rail"
	if s.appearance().Nav == "rail" {
		next = "full"
	}
	if m := r.FormValue("nav"); oneOf(m, navModes, "") != "" {
		next = m
	}
	s.Store.SetSetting("ui_nav", next)
	redirect(w, r, safeNext(strings.TrimSpace(r.FormValue("next"))))
}

// navBadges are the small counts on the rail: updates waiting (Automation) and checks failing (Systems).
func (s *Server) navBadges() map[string]int {
	out := map[string]int{}
	rs, err := s.Store.Results()
	if err != nil {
		return out
	}
	for _, r := range rs {
		if !r.OK {
			out["/systems"]++
			continue
		}
		out["/automation"] += len(r.Pending)
	}
	return out
}
