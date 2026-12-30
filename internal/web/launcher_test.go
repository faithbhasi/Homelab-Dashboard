package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

func TestAppLauncher(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer up.Close()
	h := newHarness(t)
	tok := h.signedIn()
	h.srv.Runner.Check = func(context.Context, string, map[string]string, []byte) checks.Result { // a container waits, not the machine
		return checks.Result{Checked: time.Now(), Pending: []string{"web: 1 -> 2"}}
	}
	h.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"docker"}, "name": {"Alpha"}, "url": {"http://x:2375"}, "action": {"save"}})
	add := func(name, addr string) int {
		code, _, _ := h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {name}, "url_new": {addr}, "icon_new": {"🎬"}, "sys_new": {"1"}, "check_new": {"1"}})
		return code
	}
	if code := add("Evil", "javascript:alert(1)"); code != 400 {
		t.Fatalf("javascript: link accepted, %d", code)
	}
	if code := add("Plex", up.URL); code != 303 {
		t.Fatalf("add app: %d", code)
	}
	add("Dead", "http://127.0.0.1:1")
	_, body, _ := h.get("/")
	for _, want := range []string{`href="` + up.URL + `"`, `rel="noopener noreferrer"`, `<i class="dot ok"></i><b>Plex`, `<i class="dot bad"></i><b>Dead`, "Plex", "🎬"} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	_, body, _ = h.get("/?q=ple")
	if strings.Contains(body, ">Dead<") || !strings.Contains(body, ">Plex<") {
		t.Errorf("search should filter tiles")
	}
	h.post("/apps", url.Values{"csrf": {tok}, "act": {"delete:1"}, "name_2": {"Dead"}, "url_2": {"http://127.0.0.1:1"}, "name_1": {"Plex"}, "url_1": {up.URL}})
	if _, body, _ = h.get("/"); strings.Contains(body, ">Plex<") {
		t.Errorf("app not removed")
	}
}

func TestWidgets(t *testing.T) {
	wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"current":{"temperature_2m":8.5,"weather_code":61},"daily":{"temperature_2m_max":[12.3],"temperature_2m_min":[8.4]}}`)
	}))
	defer wx.Close()
	old := weatherBase
	weatherBase = wx.URL
	defer func() { weatherBase = old }()
	h := newHarness(t)
	tok := h.signedIn()
	for typ, o := range map[string]url.Values{"clock": {"tz": {"Not/AZone"}}, "weather": {"lat": {"999"}, "lon": {"0"}}} {
		if h.addWidget(tok, typ, o) == "" {
			t.Fatalf("a bad %s was accepted", typ)
		}
	}
	h.addWidget(tok, "clock", url.Values{"tz": {"Europe/London"}})
	h.addWidget(tok, "weather", url.Values{"lat": {"51.5"}, "lon": {"-0.12"}, "place": {"Home"}})
	h.addWidget(tok, "note", url.Values{"text": {"<b>hi</b>"}})
	h.addWidget(tok, "lhealth", url.Values{"title": {"Check history"}})
	_, body, _ := h.get("/")
	for _, want := range []string{"Check history", "Europe/London", "9°C", "Rain", "&lt;b&gt;hi&lt;/b&gt;", `http-equiv="refresh" content="60;url=`} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	if strings.Contains(body, `<a href="/apps"><svg`) {
		t.Errorf("apps should not be in the sidebar")
	}
}
