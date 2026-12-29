package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Export and import of the whole overview: apps, widgets, positions, group layout, colours,
// custom CSS and appearance, as one JSON file. Import checks every value the way the forms do and
// changes nothing unless all of it is good. Uploaded images and credentials are never exported.

const layoutVersion = 1

type layoutFile struct {
	Format    int               `json:"lighthouse_layout"`
	Exported  string            `json:"exported"`
	Apps      []App             `json:"apps"`
	Bookmarks []App             `json:"bookmarks,omitempty"` // only in files from before bookmarks became apps
	Widgets   []Widget          `json:"widgets"`
	Settings  map[string]string `json:"settings"`
}

// portableSettings are the settings a layout file may carry, each with the check its value must pass.
var portableSettings = map[string]func(v string) (string, bool){
	"board_tab":        func(v string) (string, bool) { return v, v == "" || brandRe.MatchString(v) },
	"ui_title":         func(v string) (string, bool) { return v, brandRe.MatchString(v) },
	"board_cols":       func(v string) (string, bool) { return v, v == "" || atoiIn(v, 4, 24, 0) != 0 }, // only in files from before the small squares; migrateBoard uses it once
	"board_mcols":      func(v string) (string, bool) { return v, atoiIn(v, 1, boardMobileMax, 0) != 0 },
	"board_radius":     func(v string) (string, bool) { return v, v == "" || atoiIn(v, 0, 32, -1) >= 0 },
	"board_opacity":    func(v string) (string, bool) { return v, atoiIn(v, boardMinOpacity, 100, 0) != 0 },
	"board_primary":    func(v string) (string, bool) { return strings.ToLower(v), v == "" || hexRe.MatchString(v) },
	"board_secondary":  func(v string) (string, bool) { return strings.ToLower(v), v == "" || hexRe.MatchString(v) },
	"board_bg_attach":  func(v string) (string, bool) { return v, oneOf(v, bgAttaches, "") != "" },
	"board_bg_size":    func(v string) (string, bool) { return v, oneOf(v, bgSizes, "") != "" },
	"board_bg_repeat":  func(v string) (string, bool) { return v, oneOf(v, bgRepeats, "") != "" },
	"board_status_off": func(v string) (string, bool) { return v, v == "" || v == "1" },
	"board_v":          func(v string) (string, bool) { return v, v == "" || v == "2" || v == "3" || v == boardVersion },
	"board_exact":      func(v string) (string, bool) { return v, v == "" || v == "1" },
	"sample_days":      func(v string) (string, bool) { return v, v == "" || v == "1" || v == "7" },
	"board_lock":       func(v string) (string, bool) { return v, v == "" || v == "1" },
	"board_view":       func(v string) (string, bool) { return v, v == "groups" || v == "grid" },
	"board_css":        func(v string) (string, bool) { return v, len(v) <= maxCSS },
	"board_groups": func(v string) (string, bool) {
		m := map[string]groupCfg{}
		if json.Unmarshal([]byte(v), &m) != nil || len(m) > 60 {
			return "", false
		}
		for k, g := range m {
			if len([]rune(k)) > 40 || g.Cols < 0 || g.Cols > 8 || g.Size != "" && oneOf(g.Size, groupSizes, "") == "" {
				return "", false
			}
		}
		j, _ := json.Marshal(m)
		return string(j), true
	},
	"board_layout": func(v string) (string, bool) {
		m := map[string]Place{}
		if json.Unmarshal([]byte(v), &m) != nil || len(m) > boardMaxItems*2 {
			return "", false
		}
		j, _ := json.Marshal(m)
		return string(j), true
	},
	"ui_theme": func(v string) (string, bool) {
		if v == "auto" { // a file from an older version: Dark, matching the device
			return "dark", true
		}
		return v, oneOf(v, themes, "") != ""
	},
	"ui_match":      func(v string) (string, bool) { return v, v == "0" || v == "1" },
	"ui_devaccent":  func(v string) (string, bool) { return v, oneOf(v, devAccents, "") != "" },
	"ui_accent":     func(v string) (string, bool) { return v, oneOf(v, accents, "") != "" },
	"ui_acc_l":      func(v string) (string, bool) { return v, oneOf(v, accents, "") != "" || hexRe.MatchString(v) },
	"ui_acc_d":      func(v string) (string, bool) { return v, oneOf(v, accents, "") != "" || hexRe.MatchString(v) },
	"ui_font":       func(v string) (string, bool) { return v, oneOf(v, fonts, "") != "" },
	"ui_card":       func(v string) (string, bool) { return v, oneOf(v, cardSet, "") != "" },
	"ui_tile":       func(v string) (string, bool) { return v, oneOf(v, groupSizes, "") != "" },
	"board_bg_mode": func(v string) (string, bool) { return v, oneOf(v, bgModes, "") != "" },
	"board_bg_blur": func(v string) (string, bool) { return v, atoiIn(v, 0, bgMaxBlur, -1) >= 0 },
	"board_bg_dim":  func(v string) (string, bool) { return v, atoiIn(v, 0, bgMaxDim, -1) >= 0 },
	"ui_density":    func(v string) (string, bool) { return v, oneOf(v, densities, "") != "" },
	"ui_size":       func(v string) (string, bool) { return v, oneOf(v, sizes, "") != "" },
	"ui_corners":    func(v string) (string, bool) { return v, oneOf(v, cornerSet, "") != "" },
}

func (s *Server) layoutExport(w http.ResponseWriter, r *http.Request, ses *Sess) {
	f := layoutFile{Format: layoutVersion, Exported: time.Now().UTC().Format(time.RFC3339), Apps: s.loadApps(), Widgets: s.loadWidgets(), Settings: map[string]string{}}
	for k := range portableSettings {
		if v := s.Store.Setting(k, ""); v != "" {
			f.Settings[k] = v
		}
	}
	s.Store.Audit(s.actor(ses), "layout-export", "")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="lighthouse-layout.json"`)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(f)
}

func (s *Server) layoutImport(w http.ResponseWriter, r *http.Request, ses *Sess) {
	bad := func(msg string) {
		d := s.settingsData(ses, "", "Nothing was imported. "+msg)
		d["Tab"] = "backup"
		s.render(w, r, ses, "settings", 400, d)
	}
	b, err := readUpload2(r, "layout", 512<<10)
	if err != nil {
		bad(err.Error())
		return
	}
	if b == nil {
		bad("Choose a layout file first.")
		return
	}
	var f layoutFile
	if err := json.Unmarshal(b, &f); err != nil || f.Format != layoutVersion {
		bad("That is not a Lighthouse layout file.")
		return
	}
	sysOK := map[int64]bool{}
	for _, o := range s.sysOptions() {
		sysOK[o.ID] = true
	}
	if len(f.Apps)+len(f.Bookmarks) > maxApps || len(f.Widgets) > maxWidgets {
		bad("It has more apps or widgets than Lighthouse allows.")
		return
	}
	seen := map[int]bool{}
	for i := range f.Apps {
		a := &f.Apps[i]
		a.Name, a.Sub, a.Icon, a.Group = clipRunes(a.Name, 40), clipRunes(a.Sub, 60), clipRunes(a.Icon, 4), clipRunes(a.Group, 40)
		u, ok := validAppURL(a.URL)
		if a.Name == "" || !ok || a.ID < 1 || seen[a.ID] {
			bad(fmt.Sprintf("App %d (%q) is not valid.", i+1, a.Name))
			return
		}
		seen[a.ID] = true
		a.URL = u
		if !sysOK[a.System] {
			a.System = 0
		}
	}
	seen = map[int]bool{}
	for i := range f.Bookmarks {
		m := &f.Bookmarks[i]
		*m = App{ID: m.ID, Name: clipRunes(m.Name, 40), URL: m.URL, Group: clipRunes(m.Group, 40)}
		u, ok := validAppURL(m.URL)
		if m.Name == "" || !ok || m.ID < 1 || seen[m.ID] {
			bad(fmt.Sprintf("Bookmark %d (%q) is not valid.", i+1, m.Name))
			return
		}
		seen[m.ID] = true
		m.URL = u
	}
	seen = map[int]bool{}
	for i := range f.Widgets {
		x := &f.Widgets[i]
		x.Title = clipRunes(x.Title, 40)
		_, known := widgetDef(x.Type)
		if !(known || goneWidgets[x.Type]) || x.ID < 1 || seen[x.ID] {
			bad(fmt.Sprintf("Widget %d is not valid.", i+1))
			return
		}
		seen[x.ID] = true
		o := map[string]string{}
		switch x.Type {
		case "clock":
			if tz := x.Opt["tz"]; tz != "" {
				if _, err := time.LoadLocation(tz); err != nil {
					bad("A clock widget has an unknown time zone.")
					return
				}
				o["tz"] = tz
			}
		case "weather":
			for _, k := range []string{"lat", "lon"} {
				v, err := strconv.ParseFloat(x.Opt[k], 64)
				if err != nil || (k == "lat" && (v < -90 || v > 90)) || (k == "lon" && (v < -180 || v > 180)) {
					bad("A weather widget has a bad latitude or longitude.")
					return
				}
				o[k] = x.Opt[k]
			}
			o["place"] = clipRunes(x.Opt["place"], 40)
			if x.Opt["unit"] == "f" {
				o["unit"] = "f"
			}
		case "note", "text":
			o["text"] = clipRunes(x.Opt["text"], 500)
		}
		if def, ok := widgetDef(x.Type); ok {
			if id, _ := strconv.ParseInt(x.Opt["sys"], 10, 64); def.Sys && sysOK[id] {
				o["sys"] = strconv.FormatInt(id, 10)
			}
			if x.Opt["figs"] != "" {
				var keep []string
				for _, f := range strings.Split(x.Opt["figs"], ",") {
					for _, k := range def.Figs {
						if k == f {
							keep = append(keep, f)
						}
					}
				}
				if len(keep) > 0 {
					o["figs"] = strings.Join(keep, ",")
				}
			}
		}
		listOpts(x.Type, func(k string) string { return x.Opt[k] }, o)
		if x.Type == "apps" {
			if gs, ok := groupsOf(*x); ok {
				o["groups"], _ = jsonMarshal(cleanGroups(gs))
			}
		}
		if h := x.Opt["hdr"]; h == "0" || h == "1" {
			o["hdr"] = h
		}
		if n := x.Opt["refresh"]; n == "30" || n == "60" || n == "300" {
			o["refresh"] = n
		}
		x.Opt = o
	}
	clean := map[string]string{}
	for k, v := range f.Settings {
		check, ok := portableSettings[k]
		if !ok {
			continue // anything else in the file is ignored
		}
		nv, ok := check(v)
		if !ok {
			bad("The setting " + k + " has a value that is not allowed.")
			return
		}
		clean[k] = nv
	}
	// all good: replace what is there
	for k := range portableSettings {
		if v, ok := clean[k]; ok {
			s.Store.SetSetting(k, v)
		} else {
			s.Store.SetSetting(k, "")
		}
	}
	s.appsMu.Lock()
	defer s.appsMu.Unlock()
	s.saveApps(append(f.Apps, noIDs(f.Bookmarks)...)) // saveApps gives each a free id
	s.saveWidgets(f.Widgets)
	s.Store.Audit(s.actor(ses), "layout-import", fmt.Sprintf("%d apps, %d widgets", len(f.Apps)+len(f.Bookmarks), len(f.Widgets)))
	redirect(w, r, "/settings/backup"+flashParam("imported"))
}

func noIDs(list []App) []App {
	for i := range list {
		list[i].ID = 0
	}
	return list
}
