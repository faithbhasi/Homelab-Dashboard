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
	Theme     string // what <html data-theme> gets: dark | light | dev, or auto while "Match my device" is on
	Pick      string // the theme chosen by hand: dark | light | dev (kept while Match is on)
	Match     bool   // "Match my device": dark or light follows the device; Dev is never picked for you
	DevAccent string // green | amber, the neon accent of the Dev theme
	Accent    string // the palette colour of light mode, for pages that load no board.css
	AccL      string // accent on light: a palette name or #rrggbb
	AccD      string // accent on dark, the same way
	Font      string // system | inter | atkinson | mono
	Card      string // flat | outlined | raised
	Tile      string // s | m | l, for groups without their own size
	Density   string // cozy | compact
	Brand     string // the name shown in the header and the tab title
	Size      string // normal | large (text size)
	Corners   string // round | square
	Nav       string // full (icons and names) | rail (icons only)
	Clock     string // 24 | 12: how clock times are shown and picked (Settings, General)
}

var (
	themes     = []string{"dark", "light", "dev"}
	devAccents = []string{"green", "amber"}
	densities  = []string{"cozy", "compact"}
	sizes      = []string{"normal", "large"}
	cornerSet  = []string{"round", "square"}
	navModes   = []string{"full", "rail"}
	// Accent names map to colours in style.css. Keep them in step.
	accents   = []string{"blue", "violet", "teal", "green", "orange", "pink"}
	brandRe   = regexp.MustCompile(`^[A-Za-z0-9 ._()&'-]{1,30}$`)
	groupRe   = regexp.MustCompile(`^[A-Za-z0-9 ._()&'-]{0,24}$`)
	themeName = map[string]string{"light": "Light", "dark": "Dark", "dev": "Dev / Metrics"}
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
	pick, match := s.themeSettings()
	a := Appearance{
		Pick: pick, Match: match, Theme: pick, DevAccent: oneOf(s.Store.Setting("ui_devaccent", "green"), devAccents, "green"),
		Font:    oneOf(s.Store.Setting("ui_font", ""), fonts, "system"),
		Card:    oneOf(s.Store.Setting("ui_card", ""), cardSet, "outlined"),
		Tile:    oneOf(s.Store.Setting("ui_tile", ""), groupSizes, "m"),
		Density: oneOf(s.Store.Setting("ui_density", "cozy"), densities, "cozy"),
		Brand:   s.Store.Setting("ui_title", "Lighthouse"),
		Size:    oneOf(s.Store.Setting("ui_size", "normal"), sizes, "normal"),
		Corners: oneOf(s.Store.Setting("ui_corners", "round"), cornerSet, "round"),
		Nav:     oneOf(s.Store.Setting("ui_nav", "full"), navModes, "full"),
		Clock:   oneOf(s.Store.Setting("clock", "24"), []string{"24", "12"}, "24"),
	}
	// an older version had one accent name, and one colour of your own that replaced it in both modes
	old := oneOf(s.Store.Setting("ui_accent", ""), accents, "blue")
	if p := s.Store.Setting("board_primary", ""); hexRe.MatchString(p) {
		old = p
	}
	accent := func(key string) string {
		if v := s.Store.Setting(key, ""); oneOf(v, accents, "") != "" || hexRe.MatchString(v) {
			return v
		}
		return old
	}
	a.AccL, a.AccD = accent("ui_acc_l"), accent("ui_acc_d")
	a.Accent = oneOf(a.AccL, accents, "blue")
	if match {
		a.Theme = "auto"
	}
	if !brandRe.MatchString(a.Brand) {
		a.Brand = "Lighthouse"
	}
	return a
}

// themeSettings reads the theme. Older versions stored "auto" (or nothing) in ui_theme; that is migrated
// once to "Match my device" (ui_match=1) with Dark as the hand-picked theme underneath.
func (s *Server) themeSettings() (pick string, match bool) {
	raw := s.Store.Setting("ui_theme", "auto")
	if oneOf(raw, themes, "") == "" {
		raw = "dark"
		s.Store.SetSetting("ui_theme", raw)
		s.Store.SetSetting("ui_match", "1")
	}
	return raw, s.Store.Setting("ui_match", "0") == "1"
}

// nextTheme cycles dark, light, dev.
func nextTheme(cur string) string {
	for i, t := range themes {
		if t == cur {
			return themes[(i+1)%len(themes)]
		}
	}
	return "dark"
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

// themeToggle is the header button: one click moves dark, light, dev round.
func (s *Server) themeToggle(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if !s.savePending(w, r, ses) {
		return
	}
	s.Store.SetSetting("ui_theme", nextTheme(s.appearance().Pick))
	s.Store.SetSetting("ui_match", "0") // choosing by hand turns "Match my device" off
	redirect(w, r, safeNext(strings.TrimSpace(r.FormValue("next"))))
}

// navToggle is the button at the bottom of the rail: it switches between icons with names and icons only.
// The choice is stored on the server, like the theme, so it is the same on every device and the page
// is drawn the right way on first paint.
func (s *Server) navToggle(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if !s.savePending(w, r, ses) {
		return
	}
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

// navBadges are the small counts on the rail: scheduled items needing attention (Automation) and checks failing (Systems).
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
	}
	// Automation: only armed or scheduled things that need a person (failed, or not armed so they will not
	// run), never the updates that are merely waiting
	if n := len(s.taskAttention()); n > 0 {
		out["/automation"] = n
	}
	return out
}
