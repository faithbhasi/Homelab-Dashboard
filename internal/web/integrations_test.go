package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

func apiGet(h *harness, token string) (int, string) {
	req := httptest.NewRequest("GET", "/api/summary", nil)
	req.RemoteAddr = "192.0.2.7:1234"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func TestSummaryTokenIsOwnCredentialAndReadOnly(t *testing.T) {
	h, tok, sec := listHarnessSec(t)
	if c, _ := apiGet(h, ""); c != 401 {
		t.Fatalf("no token and no token set: %d", c)
	}
	// making a token needs the password and a fresh code
	if c, _, _ := h.post("/settings/summary-token", url.Values{"csrf": {tok}}); c != 401 {
		t.Fatalf("making a token without proof: %d", c)
	}
	c, body, _ := h.post("/settings/summary-token", h.stepVals(sec, tok, 30, url.Values{}))
	if c != 200 {
		t.Fatalf("make token: %d %.300s", c, body)
	}
	i := strings.Index(body, "lhs_")
	if i < 0 {
		t.Fatal("the token must be shown once")
	}
	token := body[i : i+4+43]
	if _, again, _ := h.get("/settings/alerts"); strings.Contains(again, token) {
		t.Fatal("the token must never be shown again")
	}
	if h.st.Setting(settingSummarySHA, "") == "" || strings.Contains(h.st.Setting(settingSummarySHA, ""), "lhs_") {
		t.Fatal("only a hash may be stored")
	}
	code, js := apiGet(h, token)
	if code != 200 {
		t.Fatalf("with the token: %d %s", code, js)
	}
	var got struct {
		Status  string `json:"status"`
		Watched int    `json:"systems_watched"`
		Pending int    `json:"updates_pending"`
		Systems []struct{ Name string }
	}
	if err := json.Unmarshal([]byte(js), &got); err != nil || got.Watched != 1 || got.Pending == 0 || got.Status != "updates" || got.Systems[0].Name != "Docker-VM" {
		t.Fatalf("summary: %v %s", err, js)
	}
	for _, leak := range []string{"docker-proxy", "2375", "secret", "web:"} {
		if strings.Contains(js, leak) {
			t.Errorf("the summary must carry no addresses, credentials or update lists: found %q", leak)
		}
	}
	if code, _ := apiGet(h, token+"x"); code != 401 {
		t.Fatalf("a wrong token: %d", code)
	}
	// the token reads nothing else
	req := httptest.NewRequest("GET", "/systems", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("the token must not open other pages: %d", rec.Code)
	}
	// revoking
	h.post("/settings/summary-token/revoke", url.Values{"csrf": {tok}})
	if code, _ := apiGet(h, token); code != 401 {
		t.Fatalf("revoked: %d", code)
	}
}

func TestGuideStepsAndConnectionTest(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	_, body, _ := h.get("/")
	if !strings.Contains(body, "Finish setting up Lighthouse") || !strings.Contains(body, `href="/start"`) {
		t.Error("an empty install must offer the guide on the Overview")
	}
	_, body, _ = h.get("/start")
	if !strings.Contains(body, "Add a system") || !strings.Contains(body, "Set your address") || !strings.Contains(body, "Add an alert channel") {
		t.Fatalf("the guide lacks its steps: %.400s", body)
	}
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		return checks.Result{Checked: time.Now(), System: kind, Err: nil}
	}
	h.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"docker"}, "name": {"VM"}, "url": {"http://x:2375"}, "action": {"save"}})
	waitFor(t, "the first check of the new system", func() bool { return !h.srv.busy() })
	c, body, _ := h.post("/start/test/1", url.Values{"csrf": {tok}})
	if c != 200 || !strings.Contains(body, "connected") {
		t.Fatalf("test connection: %d %.300s", c, body)
	}
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		return checks.Result{Checked: time.Now(), Err: context.DeadlineExceeded}
	}
	if _, body, _ = h.post("/start/test/1", url.Values{"csrf": {tok}}); !strings.Contains(body, "failed") {
		t.Fatal("a failed test must say so")
	}
	if c, _, _ := h.post("/start/test/999", url.Values{"csrf": {tok}}); c != 404 {
		t.Errorf("unknown system: %d", c)
	}
	h.post("/start/dismiss", url.Values{"csrf": {tok}})
	if _, body, _ = h.get("/"); strings.Contains(body, "Finish setting up Lighthouse") {
		t.Error("a dismissed guide must leave the Overview")
	}
}

func TestHealthWidget(t *testing.T) {
	h, tok := listHarness(t)
	h.post("/widgets", url.Values{"csrf": {tok}, "act": {"save"}, "type_new": {"lhealth"}})
	_, body, _ := h.get("/")
	for _, want := range []string{"Version", "Last check", "Next check", "Alert channels", "none", "Alert links"} {
		if !strings.Contains(body, want) {
			t.Errorf("health widget lacks %q", want)
		}
	}
}

func TestSavedViewsAreLinksAndShowEverywhere(t *testing.T) {
	h, tok := listHarness(t)
	c, _, to := h.post("/views/save", url.Values{"csrf": {tok}, "name": {"Failing"}, "path": {"/automation"}, "query": {"f=failed&sort=name&m=saved"}})
	if c != 303 || to != "/automation?f=failed&sort=name" {
		t.Fatalf("save: %d %q", c, to)
	}
	if c, _, _ := h.post("/views/save", url.Values{"csrf": {tok}, "name": {"<b>"}, "path": {"/automation"}}); c != 400 {
		t.Errorf("a name with markup: %d", c)
	}
	if c, _, _ := h.post("/views/save", url.Values{"csrf": {tok}, "name": {"X"}, "path": {"https://evil.example/"}}); c != 400 {
		t.Errorf("a view may only point at a page of this app: %d", c)
	}
	for _, p := range []string{"/systems", "/automation", "/"} {
		_, body, _ := h.get(p)
		if p == "/automation" && !strings.Contains(body, `href="/automation?f=failed&amp;sort=name">Failing<`) {
			t.Error("the saved view must be a chip on its page")
		}
		if !strings.Contains(body, `aria-label="Saved views"`) {
			t.Errorf("%s: the jump menu lacks the saved views", p)
		}
		if !strings.Contains(body, `aria-label="Systems"`) {
			t.Errorf("%s: the jump menu lacks the systems", p)
		}
	}
	h.post("/views/delete", url.Values{"csrf": {tok}, "name": {"Failing"}, "path": {"/automation"}})
	if _, body, _ := h.get("/automation"); strings.Contains(body, ">Failing<") {
		t.Error("a deleted view must go")
	}
}

func TestShortcutsAndPalette(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	_, body, _ := h.get("/")
	if !strings.Contains(body, `id="keys"`) || !strings.Contains(body, "Keyboard shortcuts") {
		t.Error("the shortcut list is missing")
	}
	_, js, _ := h.get("/static/filter.js")
	for _, want := range []string{"go = { o: '/'", "e.key === '?'", "input.addEventListener('input'"} {
		if !strings.Contains(js, want) {
			t.Errorf("filter.js lacks %q", want)
		}
	}
}
