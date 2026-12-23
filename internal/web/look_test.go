package web

import (
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

// look posts one sub-tab of Settings, Appearance and returns the status.
func (h *harness) look(tok, sub string, v map[string]string, files map[string][]byte) int {
	f := map[string]string{"csrf": tok, "s": sub}
	for k, x := range v {
		f[k] = x
	}
	c, _ := h.multipart("/settings/appearance", f, files)
	return c
}

func TestSettingsTabsAndSubTabs(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	_, body, _ := h.get("/settings")
	if got := plain(between(body, `class="setnav"`, "</nav>")); !strings.HasSuffix(got, "General Alerts Security Audit Appearance Backup") {
		t.Errorf("tabs: %s", got)
	}
	if strings.Contains(body, `name="alert_mode"`) {
		t.Error("the alert mode belongs to Alerts")
	}
	for path, want := range map[string][]string{
		"/settings":                         {`name="scan_time"`, `name="clock"`},
		"/settings?s=limits":                {`name="live_every"`, `name="hold_days"`},
		"/settings?s=address":               {`name="external_url"`, `action="/settings/summary-token"`},
		"/settings?s=about":                 {"Memory in use", "Data folder"},
		"/settings/alerts":                  {`name="alert_mode"`, `name="weekly_day"`, `name="url"`},
		"/settings/appearance":              {`value="light"`, `value="dark"`, `value="dev"`, `name="match"`, `value="look:terminal"`},
		"/settings/appearance?s=colours":    {`name="acc_l"`, `name="acc_d"`, `type="color"`},
		"/settings/appearance?s=layout":     {`name="density"`, `name="size"`, `name="font"`, `name="corners"`, `name="card"`, `name="tile"`, `name="nav"`},
		"/settings/appearance?s=background": {`value="gradient"`, `name="bg"`, `name="blur"`, `name="dim"`, `name="opacity"`},
		"/settings/appearance?s=name":       {`name="title"`, `name="logo"`, `name="favicon"`},
		"/settings/appearance?s=advanced":   {`name="cols"`, `name="css"`},
		"/settings/backup":                  {`value="download"`, `action="/settings/restore"`, `href="/board/export"`, `action="/board/import"`},
	} {
		c, body, _ := h.get(path)
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s (%d) lacks %s", path, c, w)
			}
		}
		if strings.HasPrefix(path, "/settings/appearance") {
			for _, w := range []string{`class="lookprev"`, ">Cancel<", "Reset to default", ">Save<"} {
				if !strings.Contains(body, w) {
					t.Errorf("%s lacks %s", path, w)
				}
			}
		}
	}
	if c, _, loc := h.get("/settings/appearance/look"); c != 303 || loc != "/settings/appearance" {
		t.Errorf("the old Look and CSS page: %d %s", c, loc)
	}
}

func TestAppearanceSavesOneSubTabAndResets(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	lay := map[string]string{"density": "compact", "size": "large", "font": "atkinson", "corners": "square", "card": "raised", "tile": "l", "nav": "rail"}
	if c := h.look(tok, "layout", lay, nil); c != 303 {
		t.Fatalf("layout: %d", c)
	}
	if c := h.look(tok, "colours", map[string]string{"acc_l": "teal", "acc_d": "custom", "acc_d_hex": "#FFAA00", "devaccent": "amber", "secondary_default": "1"}, nil); c != 303 {
		t.Fatalf("colours: %d", c)
	}
	_, body, _ := h.get("/")
	for _, w := range []string{`data-density="compact"`, `data-size="large"`, `data-font="atkinson"`, `data-corners="square"`, `data-card="raised"`, `data-nav="rail"`, `data-accent="teal"`, `data-devaccent="amber"`} {
		if !strings.Contains(body, w) {
			t.Errorf("page lacks %s", w)
		}
	}
	_, css, _ := h.get("/board.css")
	if !strings.Contains(css, "--acc-l:#0f766e;--acc-d:#ffaa00") {
		t.Errorf("light and dark have their own accent: %.300s", css)
	}
	for sub, bad := range map[string]map[string]string{
		"layout":     {"density": "huge", "size": "large", "font": "atkinson", "corners": "square", "card": "raised", "tile": "l", "nav": "rail"},
		"colours":    {"acc_l": "custom", "acc_l_hex": "red;}", "acc_d": "blue", "devaccent": "green"},
		"theme":      {"theme": "look:nothing"},
		"background": {"bg_mode": "picture", "blur": "99", "dim": "0", "opacity": "100", "bg_attach": "fixed", "bg_size": "cover", "bg_repeat": "no-repeat"},
		"name":       {"title": "<script>"},
		"advanced":   {"cols": "99", "mcols": "3"},
	} {
		if c := h.look(tok, sub, bad, nil); c != 400 {
			t.Errorf("%s with a bad value: %d", sub, c)
		}
	}
	lay["reset"] = "1"
	if c := h.look(tok, "layout", lay, nil); c != 303 {
		t.Fatal("reset")
	}
	_, body, _ = h.get("/")
	if !strings.Contains(body, `data-density="cozy"`) || !strings.Contains(body, `data-font="system"`) || !strings.Contains(body, `data-accent="teal"`) {
		t.Error("reset puts this sub-tab back and leaves the others")
	}
}

func TestReadyMadeLook(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	h.look(tok, "name", map[string]string{"title": "Homelab"}, nil)
	if n := len(looks); n < 4 || n > 6 {
		t.Fatalf("%d looks", n)
	}
	for _, l := range looks {
		if c := h.look(tok, "theme", map[string]string{"theme": "look:" + l.Key}, nil); c != 303 {
			t.Errorf("%s: %d", l.Key, c)
		}
		for k, v := range l.Set {
			if check := portableSettings[k]; check == nil {
				t.Errorf("%s sets %s, which a layout file cannot carry", l.Key, k)
			} else if _, ok := check(v); !ok {
				t.Errorf("%s: %s=%q is not allowed", l.Key, k, v)
			}
		}
	}
	h.look(tok, "theme", map[string]string{"theme": "look:terminal"}, nil)
	_, body, _ := h.get("/")
	if !strings.Contains(body, `data-theme="dev"`) || !strings.Contains(body, "Homelab") {
		t.Error("a look sets the theme and keeps the name")
	}
}

func TestHardToReadAccentIsFlagged(t *testing.T) {
	if c := contrast("#ffffff", "#000000"); c < 20.9 || c > 21.1 {
		t.Errorf("black on white is 21:1, got %.2f", c)
	}
	h := newHarness(t)
	tok := h.signedIn()
	hidden := regexp.MustCompile(`data-warn="(\w)" hidden`)
	h.look(tok, "colours", map[string]string{"acc_l": "custom", "acc_l_hex": "#ffff66", "acc_d": "custom", "acc_d_hex": "#ffff66", "devaccent": "green", "secondary_default": "1"}, nil)
	_, body, _ := h.get("/settings/appearance?s=colours")
	if m := hidden.FindAllStringSubmatch(body, -1); len(m) != 1 || m[0][1] != "d" {
		t.Errorf("pale yellow is unreadable on light only: %v", m)
	}
	// the words on a button in that colour are dark, not white
	if _, css, _ := h.get("/board.css"); !strings.Contains(css, "html[data-theme=light]{--accfg:#0b0f17}") {
		t.Error("button text must follow the colour")
	}
}

func TestBackgroundChoices(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	v := map[string]string{"bg_mode": "gradient", "blur": "0", "dim": "0", "opacity": "90", "bg_attach": "fixed", "bg_size": "cover", "bg_repeat": "no-repeat"}
	h.look(tok, "background", v, nil)
	if _, css, _ := h.get("/board.css"); !strings.Contains(css, "radial-gradient") || strings.Contains(css, "/board/img/bg") {
		t.Error("gradient")
	}
	v["bg_mode"] = "picture"
	if c := h.look(tok, "background", v, nil); c != 400 {
		t.Errorf("a picture background needs a picture: %d", c)
	}
	v["blur"], v["dim"] = "8", "40"
	if c := h.look(tok, "background", v, map[string][]byte{"bg": pngBytes(t, 32, 32)}); c != 303 {
		t.Fatalf("picture: %d", c)
	}
	_, css, _ := h.get("/board.css")
	for _, w := range []string{"url(/board/img/bg?v=", "blur(8px)", "var(--bg) 40%", "var(--card) 90%"} {
		if !strings.Contains(css, w) {
			t.Errorf("board.css lacks %s", w)
		}
	}
	v["bg_mode"] = "none"
	h.look(tok, "background", v, nil)
	if _, css, _ := h.get("/board.css"); strings.Contains(css, "/board/img/bg") {
		t.Error("none")
	}
}

func TestFontsComeFromLighthouse(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	b, _ := os.ReadFile("static/style.css")
	for _, m := range regexp.MustCompile(`url\(([^)]+)\)`).FindAllStringSubmatch(string(b), -1) {
		if !strings.HasPrefix(m[1], "/static/") {
			t.Errorf("style.css loads %s", m[1])
			continue
		}
		if c, _, _ := h.get(m[1]); c != 200 {
			t.Errorf("%s: %d", m[1], c)
		}
	}
	resp, err := h.c.Get(h.ts.URL + "/settings")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "font-src 'self'") || !strings.Contains(csp, "default-src 'none'") {
		t.Error(csp)
	}
}

func TestAlertModeIsSavedOnAlerts(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	c, _, loc := h.post("/settings", url.Values{"csrf": {tok}, "action": {"general"}, "group": {"alerts"}, "alert_mode": {"weekly"}, "weekly_day": {"Friday"}})
	if c != 303 || !strings.HasPrefix(loc, "/settings/alerts") || h.st.Setting("alert_mode", "") != "weekly" {
		t.Errorf("%d %s", c, loc)
	}
	c, body, _ := h.post("/settings", url.Values{"csrf": {tok}, "action": {"general"}, "group": {"alerts"}, "alert_mode": {"never"}, "weekly_day": {"Friday"}})
	if c != 400 || !strings.Contains(body, `name="alert_mode"`) {
		t.Errorf("a bad value must answer on the same tab: %d", c)
	}
}
