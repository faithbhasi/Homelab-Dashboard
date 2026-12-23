package web

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
)

// Settings, Appearance: one form for each sub-tab. A form saves only its own settings, so nothing typed on one
// sub-tab can change another.

var (
	lookSubs = []string{"theme", "colours", "layout", "background", "name", "advanced"}
	// lookKeys are the settings of each sub-tab. "Reset to default" empties them, and an empty value reads as the default.
	lookKeys = map[string][]string{
		"theme":      {"ui_theme", "ui_match"},
		"colours":    {"ui_acc_l", "ui_acc_d", "ui_accent", "board_primary", "ui_devaccent", "board_secondary"},
		"layout":     {"ui_density", "ui_size", "ui_font", "ui_corners", "board_radius", "ui_card", "ui_tile", "ui_nav"},
		"background": {"board_bg_mode", "board_bg_blur", "board_bg_dim", "board_opacity", "board_bg_attach", "board_bg_size", "board_bg_repeat"},
		"name":       {"ui_title", "board_tab"},
		"advanced":   {"board_cols", "board_mcols", "board_css", "board_groups", "board_status_off"},
	}
	lookImages = map[string][]string{"background": {"bg"}, "name": {"logo", "favicon"}}

	fonts     = []string{"system", "inter", "atkinson", "mono"}
	fontName  = map[string]string{"system": "Your device's own", "inter": "Inter", "atkinson": "Atkinson Hyperlegible: easiest to read", "mono": "JetBrains Mono"}
	cardSet   = []string{"flat", "outlined", "raised"}
	bgModes   = []string{"none", "gradient", "picture"}
	bgMaxBlur = 20
	bgMaxDim  = 90

	// accentHex is each palette colour on a light and on a dark background. style.css draws the choices with the same values.
	accentHex = map[string][2]string{
		"blue": {"#006fff", "#4797ff"}, "violet": {"#7c3aed", "#a78bfa"}, "teal": {"#0f766e", "#2dd4bf"},
		"green": {"#15803d", "#4ade80"}, "orange": {"#c2410c", "#fb923c"}, "pink": {"#be185d", "#f472b6"},
	}
)

// look is a ready-made combination. It fills in settings of several sub-tabs; the name, the pictures and the grid stay.
type look struct {
	Key, Name, Help string
	Set             map[string]string
}

func mkLook(key, name, help, theme, match, accent, font, corners, card, bg string) look {
	return look{key, name, help, map[string]string{"ui_theme": theme, "ui_match": match, "ui_acc_l": accent, "ui_acc_d": accent, "board_primary": "", "ui_devaccent": "green",
		"ui_font": font, "ui_corners": corners, "board_radius": "", "ui_card": card, "board_bg_mode": bg}}
}

var looks = []look{
	mkLook("lighthouse", "Lighthouse", "The default, follows your device", "dark", "1", "blue", "system", "round", "outlined", "none"),
	mkLook("daylight", "Daylight", "Light, teal, raised cards", "light", "0", "teal", "inter", "round", "raised", "gradient"),
	mkLook("midnight", "Midnight", "Dark, violet, soft gradient", "dark", "0", "violet", "inter", "round", "outlined", "gradient"),
	mkLook("harbour", "Harbour", "Dark, orange, flat cards", "dark", "0", "orange", "atkinson", "round", "flat", "none"),
	mkLook("terminal", "Terminal", "Dev theme, green, square", "dev", "0", "green", "mono", "square", "outlined", "none"),
}

// accentOf gives the colour of a stored accent, which is a palette name or #rrggbb.
func accentOf(v string, dark int) string {
	if h, ok := accentHex[v]; ok {
		return h[dark]
	}
	return v
}

// contrast is the WCAG contrast ratio of two #rrggbb colours, 1 to 21.
func contrast(a, b string) float64 {
	lum := func(hex string) float64 {
		n, _ := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
		ch := func(v uint64) float64 {
			c := float64(v&255) / 255
			if c <= 0.04045 {
				return c / 12.92
			}
			return math.Pow((c+0.055)/1.055, 2.4)
		}
		return 0.2126*ch(n>>16) + 0.7152*ch(n>>8) + 0.0722*ch(n)
	}
	x, y := lum(a), lum(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

// The card colours of the light and dark themes in style.css, and the lowest contrast for text on them that raises no warning.
var themeCard = [2]string{"#ffffff", "#111a2b"}

const readable = 4

func hardToRead(accent string, dark int) bool {
	return hexRe.MatchString(accent) && contrast(accent, themeCard[dark]) < readable
}

// inkOn is the text colour for a button in the given colour.
func inkOn(hex string) string {
	if contrast(hex, "#0b0f17") > contrast(hex, "#ffffff") {
		return "#0b0f17"
	}
	return "#ffffff"
}

func (s *Server) lookPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.renderLook(w, r, ses, oneOf(r.URL.Query().Get("s"), lookSubs, "theme"), 200, flashFrom(r), "")
}

func (s *Server) renderLook(w http.ResponseWriter, r *http.Request, ses *Sess, sub string, status int, ok, bad string) {
	b, ap := s.board(), s.appearance()
	custom := func(v string, dark int) string {
		if hexRe.MatchString(v) {
			return v
		}
		return accentOf(v, dark)
	}
	s.render(w, r, ses, "look", status, map[string]any{"Title": "Settings", "Tab": "appearance", "Sub": sub, "OK": ok, "Bad": bad, "B": b,
		"Subs": lookSubs, "SubName": map[string]string{"theme": "Theme", "colours": "Colours", "layout": "Layout and text", "background": "Background", "name": "Name and logo", "advanced": "Advanced"},
		"Themes": []string{"light", "dark", "dev"}, "ThemeName": map[string]string{"light": "Light", "dark": "Dark", "dev": "Dev"}, "Looks": looks,
		"Accents": accents, "AccentHex": accentHex, "DevAccents": devAccents, "HexL": custom(ap.AccL, 0), "HexD": custom(ap.AccD, 1),
		"WarnL": hardToRead(ap.AccL, 0), "WarnD": hardToRead(ap.AccD, 1), "SecondaryVal": orStr(b.Secondary, "#7c3aed"),
		"Fonts": fonts, "FontName": fontName, "Attaches": bgAttaches, "Sizes": bgSizes, "Repeats": bgRepeats, "GroupList": s.groupList()})
}

func (s *Server) lookPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	sub := oneOf(r.FormValue("s"), lookSubs, "theme")
	done := func(what string) {
		s.Store.Audit(s.actor(ses), "appearance", what)
		to := "/settings/appearance"
		if sub != "theme" {
			to += "?s=" + sub + "&m=" + flashCode("saved")
		} else {
			to += flashParam("saved")
		}
		redirect(w, r, to)
	}
	if r.FormValue("reset") == "1" {
		for _, k := range lookKeys[sub] {
			s.Store.SetSetting(k, "")
		}
		for _, kind := range lookImages[sub] {
			s.removeImage(kind)
		}
		done("reset " + sub)
		return
	}
	set, msg := s.lookValues(r, sub)
	// read every upload before anything is saved, so a bad file changes nothing
	up := map[string][]byte{}
	for _, kind := range lookImages[sub] {
		if msg != "" {
			break
		}
		b, err := readUpload(r, kind, imageKinds[kind])
		if err == nil && b != nil {
			if _, err = sniffImage(b, kind); err != nil {
				err = fmt.Errorf("the %s: %w", imageLabels[kind], err)
			}
		}
		if err != nil {
			msg = sentence(err.Error()) + "."
		} else if b != nil {
			up[kind] = b
		}
	}
	if msg == "" && set["board_bg_mode"] == "picture" && up["bg"] == nil && (s.imageStamp("bg") == "" || r.FormValue("remove_bg") == "1") {
		msg = "Choose a picture first."
	}
	if msg != "" {
		s.renderLook(w, r, ses, sub, 400, "", msg)
		return
	}
	for _, kind := range lookImages[sub] {
		if b := up[kind]; b != nil {
			if err := s.saveImage(kind, b); err != nil {
				s.fail(w, r, ses, 500, "Could not save the "+imageLabels[kind]+": "+err.Error())
				return
			}
		} else if r.FormValue("remove_"+kind) == "1" {
			s.removeImage(kind)
		}
	}
	for k, v := range set {
		s.Store.SetSetting(k, v)
	}
	done(sub)
}

// lookValues reads and checks the form of one sub-tab. It returns the settings to store, or a message for the person.
func (s *Server) lookValues(r *http.Request, sub string) (map[string]string, string) {
	const pick = "Pick one of the listed options."
	set := map[string]string{}
	f := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	choice := func(key, field string, list []string) bool {
		set[key] = f(field)
		return oneOf(set[key], list, "") != ""
	}
	num := func(key, field string, lo, hi int) bool {
		set[key] = f(field)
		return atoiIn(set[key], lo, hi, lo-1) >= lo
	}
	switch sub {
	case "theme":
		if k, ok := strings.CutPrefix(f("theme"), "look:"); ok {
			for _, l := range looks {
				if l.Key == k {
					return l.Set, ""
				}
			}
			return nil, pick
		}
		if !choice("ui_theme", "theme", themes) {
			return nil, pick
		}
		set["ui_match"] = map[bool]string{true: "1", false: "0"}[f("match") == "1"]
	case "colours":
		for key, field := range map[string]string{"ui_acc_l": "acc_l", "ui_acc_d": "acc_d"} {
			v := f(field)
			if v == "custom" {
				if v = strings.ToLower(f(field + "_hex")); !hexRe.MatchString(v) {
					return nil, "Colours must look like #2563eb."
				}
			} else if oneOf(v, accents, "") == "" {
				return nil, pick
			}
			set[key] = v
		}
		set["board_primary"] = "" // the older setting, one colour for both
		if !choice("ui_devaccent", "devaccent", devAccents) {
			return nil, pick
		}
		set["board_secondary"] = ""
		if f("secondary_default") != "1" {
			if set["board_secondary"] = strings.ToLower(f("secondary")); !hexRe.MatchString(set["board_secondary"]) {
				return nil, "Colours must look like #2563eb."
			}
		}
	case "layout":
		if !choice("ui_density", "density", densities) || !choice("ui_size", "size", sizes) || !choice("ui_font", "font", fonts) || !choice("ui_corners", "corners", cornerSet) ||
			!choice("ui_card", "card", cardSet) || !choice("ui_tile", "tile", groupSizes) || !choice("ui_nav", "nav", navModes) {
			return nil, pick
		}
		if set["board_radius"] = f("radius"); set["board_radius"] != "" && !num("board_radius", "radius", 0, 32) {
			return nil, "The corner radius is 0 to 32 pixels, or empty for the choice above it."
		}
	case "background":
		if !choice("board_bg_mode", "bg_mode", bgModes) || !choice("board_bg_attach", "bg_attach", bgAttaches) || !choice("board_bg_size", "bg_size", bgSizes) || !choice("board_bg_repeat", "bg_repeat", bgRepeats) {
			return nil, pick
		}
		if !num("board_bg_blur", "blur", 0, bgMaxBlur) || !num("board_bg_dim", "dim", 0, bgMaxDim) || !num("board_opacity", "opacity", boardMinOpacity, 100) {
			return nil, fmt.Sprintf("Blur is 0 to %d pixels, dimming 0 to %d percent, and cards %d to 100 percent.", bgMaxBlur, bgMaxDim, boardMinOpacity)
		}
	case "name":
		set["ui_title"], set["board_tab"] = orStr(f("title"), "Lighthouse"), f("tab")
		if !brandRe.MatchString(set["ui_title"]) || set["board_tab"] != "" && !brandRe.MatchString(set["board_tab"]) {
			return nil, "The name can be up to 30 letters, numbers, spaces or . _ ( ) & ' -"
		}
	case "advanced":
		if !num("board_cols", "cols", boardMinCols, boardMaxCols) || !num("board_mcols", "mcols", 1, boardMobileMax) {
			return nil, fmt.Sprintf("Columns must be %d to %d on a computer and 1 to %d on a phone.", boardMinCols, boardMaxCols, boardMobileMax)
		}
		if set["board_css"] = strings.ReplaceAll(r.FormValue("css"), "\r\n", "\n"); len(set["board_css"]) > maxCSS {
			return nil, fmt.Sprintf("The custom CSS is limited to %d KB.", maxCSS>>10)
		}
		gcfg := map[string]groupCfg{}
		for i := range 60 {
			n := strconv.Itoa(i)
			if name := clipRunes(r.FormValue("gname_"+n), 40); name != "" {
				gcfg[name] = groupCfg{Cols: atoiIn(r.FormValue("gcols_"+n), 0, 8, 0), Size: oneOf(r.FormValue("gsize_"+n), groupSizes, "")}
			}
		}
		set["board_groups"], _ = jsonMarshal(gcfg)
		set["board_status_off"] = f("status_off")
		if set["board_status_off"] != "1" {
			set["board_status_off"] = ""
		}
	}
	return set, ""
}
