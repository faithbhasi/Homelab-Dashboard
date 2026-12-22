package web

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// The rail lists Overview, Systems and Automation in that order with Settings last; the user menu is in the top bar only.
func TestShellRailOrderAndSingleUserMenu(t *testing.T) {
	h := newHarness(t)
	h.setupAdmin()
	_, body, _ := h.get("/")
	i := strings.Index(body, `<aside class="rail"`)
	rail := body[i : i+strings.Index(body[i:], `</aside>`)]
	last := -1
	for _, want := range []string{`href="/" `, `href="/systems"`, `href="/automation"`, `href="/settings"`} {
		at := strings.Index(rail, want)
		if at < 0 || at < last {
			t.Fatalf("rail item %s missing or out of order", want)
		}
		last = at
	}
	if strings.Contains(rail, `class="menu"`) || strings.Contains(rail, "Sign out") {
		t.Error("the user menu must not be in the rail")
	}
	if n := strings.Count(body, `class="menu"`); n != 1 {
		t.Errorf("want one user menu, got %d", n)
	}
	top := body[strings.Index(body, `<header class="topbar"`):]
	top = top[:strings.Index(top, `</header>`)]
	for _, want := range []string{`class="themeform"`, `class="menu"`, "Sign out", "Lighthouse "} {
		if !strings.Contains(top, want) {
			t.Errorf("top bar lacks %s", want)
		}
	}
	if strings.Index(top, `class="themeform"`) > strings.Index(top, `class="menu"`) {
		t.Error("the user menu belongs right of the theme button")
	}
	for _, p := range []string{`data-tip="Overview"`, `data-tip="Systems"`, `data-tip="Automation"`, `data-tip="Settings"`} {
		if !strings.Contains(rail, p) {
			t.Errorf("rail lacks tooltip %s", p)
		}
	}
	if strings.Contains(body, "navhover") {
		t.Error("hovering must never expand the rail")
	}
}

func TestShellSignOut(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	if c, _, _ := h.post("/logout", url.Values{"csrf": {tok}}); c != 303 {
		t.Fatalf("sign out: %d", c)
	}
	if c, _, _ := h.get("/settings"); c == 200 {
		t.Error("still signed in after Sign out")
	}
}

func TestSettingsOrderAndCurrentPage(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	paths := []string{"/settings", "/settings/alerts", "/settings/credentials", "/settings/audit", "/settings/backup", "/settings/appearance"}
	names := []string{"General", "Alerts", "Logins &amp; credentials", "Audit", "Backup", "Appearance"}
	for n, p := range paths {
		_, body, _ := h.get(p)
		a := strings.Index(body, `class="setnav"`)
		nav := body[a : a+strings.Index(body[a:], `</nav>`)]
		last := -1
		for _, name := range names {
			at := strings.Index(nav, ">"+name+"</a>")
			if at < last {
				t.Fatalf("%s: tab %s out of order", p, name)
			}
			last = at
		}
		cur := regexp.MustCompile(`aria-current="page">([^<]+)</a>`).FindAllStringSubmatch(nav, -1)
		if len(cur) != 1 || cur[0][1] != names[n] {
			t.Errorf("%s: aria-current %v, want %s", p, cur, names[n])
		}
		if !strings.Contains(body, `aria-current="page" data-tip="Settings"`) {
			t.Errorf("%s: Settings not lit in the rail", p)
		}
	}
}

func TestGeneralSettingsSaveAndValidate(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	base := func() url.Values {
		return url.Values{"csrf": {tok}, "action": {"general"}, "scan_time": {"03:00"}, "alert_mode": {"daily"}, "weekly_day": {"Monday"}, "arm_hours": {"24"}, "refresh": {"daily"},
			"live_every": {"30"}, "hold_days": {"3"}, "session_hours": {"8"}, "external_url": {"https://lighthouse.example.net/"}}
	}
	if c, _, _ := h.post("/settings", base()); c != 303 {
		t.Fatalf("save: %d", c)
	}
	_, body, _ := h.get("/settings")
	for _, want := range []string{`<option value="30" selected>Every 30 seconds (as set before)`, `value="3"`, `value="8"`, `value="https://lighthouse.example.net"`} {
		if !strings.Contains(body, want) {
			t.Errorf("General lacks %s", want)
		}
	}
	_, logins, _ := h.get("/settings/credentials")
	for _, want := range []string{"Keep stored logins encrypted", "Also require my password", "Registry logins", "Change password"} {
		if !strings.Contains(logins, want) {
			t.Errorf("Logins & credentials lacks %s", want)
		}
	}
	// each card saves on its own: saving one group leaves the others as they were
	one := url.Values{"csrf": {tok}, "action": {"general"}, "group": {"url"}, "external_url": {"https://other.example.net"}}
	if c, _, _ := h.post("/settings", one); c != 303 {
		t.Fatalf("save one card: %d", c)
	}
	_, body, _ = h.get("/settings")
	if !strings.Contains(body, `value="https://other.example.net"`) || !strings.Contains(body, `<option value="30" selected>Every 30 seconds (as set before)`) {
		t.Error("saving the URL card must not change the limits")
	}
	for k, v := range map[string]string{"live_every": "5", "hold_days": "99", "session_hours": "0", "external_url": "https://x.example/path"} {
		f := base()
		f.Set(k, v)
		if c, _, _ := h.post("/settings", f); c != 400 {
			t.Errorf("%s=%s must be refused, got %d", k, v, c)
		}
	}
}
