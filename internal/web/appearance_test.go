package web

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (h *harness) signedIn() string {
	sec, _ := h.setupAdmin()
	tok := h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.signIn(sec, 30)
	return h.csrf("/settings")
}

func TestThemeToggleCyclesAndNeverRedirectsOffSite(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	if code, _, _ := h.post("/theme", url.Values{"next": {"/"}}); code != 403 {
		t.Fatalf("the toggle must need the CSRF token, got %d", code)
	}
	want := []string{"light", "dev", "dark"} // starts on Match my device (Dark underneath)
	for i, w := range want {
		code, _, loc := h.post("/theme", url.Values{"csrf": {tok}, "next": {"/settings"}})
		if code != 303 || loc != "/settings" {
			t.Fatalf("toggle %d: %d %q", i, code, loc)
		}
		if _, body, _ := h.get("/settings"); !strings.Contains(body, `data-theme="`+w+`"`) {
			t.Fatalf("after toggle %d the page should be %s", i, w)
		}
	}
	for _, evil := range []string{"//evil.example", "https://evil.example/", "/\\evil.example", "javascript:alert(1)", ""} {
		if _, _, loc := h.post("/theme", url.Values{"csrf": {tok}, "next": {evil}}); loc != "/" {
			t.Errorf("next=%q redirected to %q, want /", evil, loc)
		}
	}
}

func TestAppearanceSettingsAreValidatedAndEscaped(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	post := func(v url.Values) (int, string) {
		v.Set("csrf", tok)
		v.Set("action", "appearance")
		c, b, _ := h.post("/settings", v)
		return c, b
	}
	good := url.Values{"theme": {"dark"}, "accent": {"violet"}, "density": {"compact"}, "title": {"Home Lab"}}
	if c, b := post(good); c != 303 {
		t.Fatalf("valid appearance: %d %.200s", c, b)
	}
	_, body, _ := h.get("/")
	for _, w := range []string{`data-theme="dark"`, `data-accent="violet"`, `data-density="compact"`, `<span>Home Lab</span>`, `<title>Overview · Home Lab</title>`} {
		if !strings.Contains(body, w) {
			t.Errorf("page is missing %s", w)
		}
	}
	for name, bad := range map[string]url.Values{
		"theme":   {"theme": {"neon"}, "accent": {"blue"}, "density": {"cozy"}, "title": {"x"}},
		"accent":  {"theme": {"auto"}, "accent": {`red" onload="x`}, "density": {"cozy"}, "title": {"x"}},
		"density": {"theme": {"auto"}, "accent": {"blue"}, "density": {"huge"}, "title": {"x"}},
		"markup":  {"theme": {"auto"}, "accent": {"blue"}, "density": {"cozy"}, "title": {"<script>alert(1)</script>"}},
		"long":    {"theme": {"auto"}, "accent": {"blue"}, "density": {"cozy"}, "title": {strings.Repeat("a", 31)}},
	} {
		if c, _ := post(bad); c != 400 {
			t.Errorf("%s: want 400, got %d", name, c)
		}
	}
	// even a value planted straight in the database cannot put markup on the page
	h.st.SetSetting("ui_title", `"><script>alert(1)</script>`)
	h.st.SetSetting("ui_accent", `x" onload="y`)
	_, body, _ = h.get("/")
	if strings.Count(body, "<script") != strings.Count(body, `<script src="/static/`) || strings.Contains(body, "<script>") || strings.Contains(body, "onload") || !strings.Contains(body, `data-accent="blue"`) {
		t.Errorf("a tampered setting reached the page:\n%.600s", body)
	}
}

func TestGroupsHeadingsAndValidation(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	add := func(name, group string) int {
		c, _, _ := h.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"docker"}, "name": {name}, "url": {"http://10.0.0.1:2375"}, "group": {group}, "action": {"save"}})
		return c
	}
	if c := add("Alpha", "Rack"); c != 200 {
		t.Fatalf("grouped system: %d", c)
	}
	add("Loose", "")
	if c := add("Bad", "<img src=x>"); c != 400 {
		t.Fatalf("a group with markup must be refused, got %d", c)
	}
	_, body, _ := h.get("/systems")
	if !strings.Contains(body, "Host · Rack") || !strings.Contains(body, "Loose") {
		t.Errorf("a host's own group label is missing")
	}
}

func TestSnapshotDownloadNeedsPasswordAndLeavesNothingBehind(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	tok := h.csrf("/settings")
	dl := func(v url.Values) (int, string) {
		c, b, _ := h.post("/settings", v)
		return c, b
	}
	if c, _ := dl(url.Values{"action": {"download"}, "lh_password": {goodPW}}); c != 403 {
		t.Fatalf("no CSRF token: %d", c)
	}
	resp, err := h.c.PostForm(h.ts.URL+"/settings", url.Values{"csrf": {tok}, "action": {"download"}, "lh_password": {"wrong password!!"}})
	if err != nil {
		t.Fatal(err)
	}
	if code, body, _ := h.read(resp); code != 401 || strings.HasPrefix(body, "SQLite") || resp.Header.Get("Content-Disposition") != "" {
		t.Fatalf("a wrong password must not yield a file: %d", code)
	}
	resp, err = h.c.PostForm(h.ts.URL+"/settings", h.stepVals(sec, tok, 30, url.Values{"action": {"download"}}))
	if err != nil {
		t.Fatal(err)
	}
	code, body, _ := h.read(resp)
	if code != 200 || !strings.HasPrefix(body, "SQLite format 3") {
		t.Fatalf("snapshot: %d %.40q", code, body)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") || resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("headers: %q %q", cd, resp.Header.Get("Cache-Control"))
	}
	left, _ := filepath.Glob(filepath.Join(h.srv.DataDir, "backups", "*"))
	for _, f := range left {
		if strings.Contains(f, "download-") {
			t.Errorf("temporary snapshot left behind: %s", f)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(h.srv.DataDir, "backups")); len(entries) != 0 {
		t.Errorf("backup folder should be empty, has %d", len(entries))
	}
	_, audit, _ := h.get("/settings/audit")
	if !strings.Contains(audit, "backup-downloaded") || !strings.Contains(audit, "backup-download-denied") {
		t.Errorf("both the failed and the successful download must be audited")
	}
}

func TestNoteTone(t *testing.T) {
	for n, want := range map[string]string{
		"docker live-restore: disabled":                   "info",
		"major version available: 2.0":                    "info",
		"web: could not check nginx:latest: UNAUTHORIZED": "warn",
		"reboot required":                                 "warn",
		"app: runs an image that is no longer tagged.":    "warn",
	} {
		if got := noteTone(n); got != want {
			t.Errorf("%q: %s, want %s", n, got, want)
		}
	}
}

func TestThemeToggleKeepsThePageAndQuery(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	for next, want := range map[string]string{
		"/systems/new?kind=docker": "/systems/new?kind=docker",
		"/systems/3":               "/systems/3",
		"/?x=1":                    "/?x=1",
		"/a\nb":                    "/",
		"//evil.example/x":         "/",
	} {
		if _, _, loc := h.post("/theme", url.Values{"csrf": {tok}, "next": {next}}); loc != want {
			t.Errorf("next=%q -> %q, want %q", next, loc, want)
		}
	}
}

func TestTextSizeAndCornersAreSavedValidatedAndOptional(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	base := func() url.Values {
		return url.Values{"csrf": {tok}, "action": {"appearance"}, "theme": {"dark"}, "accent": {"blue"}, "density": {"cozy"}}
	}
	v := base()
	v.Set("size", "large")
	v.Set("corners", "square")
	if code, _, _ := h.post("/settings", v); code != 303 {
		t.Fatalf("valid options rejected: %d", code)
	}
	if _, body, _ := h.get("/"); !strings.Contains(body, `data-size="large"`) || !strings.Contains(body, `data-corners="square"`) {
		t.Fatal("size and corners were not applied")
	}
	// A form that leaves them out keeps what was saved.
	if code, _, _ := h.post("/settings", base()); code != 303 {
		t.Fatal("older form was rejected")
	}
	if _, body, _ := h.get("/"); !strings.Contains(body, `data-size="large"`) {
		t.Fatal("omitting the field reset the setting")
	}
	for _, bad := range []url.Values{{"size": {"huge"}}, {"corners": {"x\" onload=\""}}} {
		v := base()
		for k, vals := range bad {
			v[k] = vals
		}
		if code, _, _ := h.post("/settings", v); code != 400 {
			t.Errorf("%v accepted: %d", bad, code)
		}
	}
}

func TestThemesMigrateFromAutoAndMatchMyDevice(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	h.st.SetSetting("ui_theme", "auto") // what older versions stored
	if _, body, _ := h.get("/settings"); !strings.Contains(body, `data-theme="auto"`) {
		t.Fatal("an old auto setting must become Match my device")
	}
	if h.st.Setting("ui_theme", "") != "dark" || h.st.Setting("ui_match", "") != "1" {
		t.Fatalf("migration wrote %q / %q", h.st.Setting("ui_theme", ""), h.st.Setting("ui_match", ""))
	}
	post := func(v url.Values) int {
		v.Set("csrf", tok)
		v.Set("action", "appearance")
		v.Set("accent", "blue")
		v.Set("density", "cozy")
		c, _, _ := h.post("/settings", v)
		return c
	}
	if c := post(url.Values{"theme": {"dev"}, "devaccent": {"amber"}}); c != 303 {
		t.Fatalf("saving dev: %d", c)
	}
	_, body, _ := h.get("/settings/appearance")
	for _, w := range []string{`data-theme="dev"`, `data-devaccent="amber"`} {
		if !strings.Contains(body, w) {
			t.Errorf("missing %s", w)
		}
	}
	if c := post(url.Values{"theme": {"dev"}, "match": {"1"}}); c != 303 {
		t.Fatal(c)
	}
	if _, body, _ := h.get("/settings"); !strings.Contains(body, `data-theme="auto"`) {
		t.Error("Match my device must give data-theme=auto")
	}
	if c := post(url.Values{"theme": {"neon"}}); c != 400 {
		t.Errorf("unknown theme: %d", c)
	}
	if c := post(url.Values{"theme": {"dark"}, "devaccent": {"red"}}); c != 400 {
		t.Errorf("unknown dev accent: %d", c)
	}
}

func TestThemeTokensLiveInOnePlace(t *testing.T) {
	b, err := os.ReadFile("static/style.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{"html[data-theme=dark]{--bg:#0b1220", "--card:#111a2b", "--line:#1e2a40", "html[data-theme=dev]{--bg:#0a0f0d", "#39ff88", "JetBrains Mono"} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css lacks %s", want)
		}
	}
	i := strings.Index(css, "THEME TOKENS")
	if i < 0 {
		t.Fatal("no token block")
	}
	if strings.Contains(css[:i], "data-theme=dark") || strings.Contains(css[:i], "prefers-color-scheme:dark") {
		t.Error("theme colours must be defined only in the token block")
	}
}

func TestSecondaryAndIconButtonsKeepAVisibleEdgeInEveryTheme(t *testing.T) {
	b, err := os.ReadFile("static/style.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	if n := strings.Count(css, "--ctl:"); n < 4 { // light, dark, auto (match my device), dev
		t.Errorf("every theme needs a --ctl edge colour, found %d", n)
	}
	if !strings.Contains(css, "button.secondary,.btn.secondary,button.icon{border:1px solid var(--ctl)}") {
		t.Error("Close and the theme switch must use the --ctl edge")
	}
}
