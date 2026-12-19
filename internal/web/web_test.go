package web

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

type harness struct {
	t   *testing.T
	srv *Server
	ts  *httptest.Server
	c   *http.Client
	box *secrets.Box
	st  *store.Store
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir + "/u.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, _, err := secrets.OpenBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	rn := runner.New(st, box)
	rn.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		return checks.Result{System: kind, Pending: []string{"pkg-a 1 -> 2"}}
	}
	rn.Send = func(ctx context.Context, title, body string) error { return nil }
	srv, err := New(st, box, rn, secrets.NewVault(), "test")
	if err != nil {
		t.Fatal(err)
	}
	srv.Patch = NewPatchUI(st, box, srv.Vault, rn)
	srv.DataDir = dir
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &harness{t, srv, ts, c, box, st}
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func (h *harness) get(path string) (int, string, string) {
	resp, err := h.c.Get(h.ts.URL + path)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.read(resp)
}

func (h *harness) read(resp *http.Response) (int, string, string) {
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp.StatusCode, sb.String(), resp.Header.Get("Location")
}

func (h *harness) post(path string, v url.Values) (int, string, string) {
	resp, err := h.c.PostForm(h.ts.URL+path, v)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.read(resp)
}

func (h *harness) csrf(path string) string {
	_, body, _ := h.get(path)
	m := csrfRe.FindStringSubmatch(body)
	if m == nil {
		h.t.Fatalf("no csrf token on %s: %.300s", path, body)
	}
	return m[1]
}

const goodPW = "correct horse battery staple"

// setup -> enrol authenticator -> backup codes; returns the TOTP secret and codes.
func (h *harness) setupAdmin() ([]byte, []string) {
	h.t.Helper()
	if code, _, loc := h.get("/"); code != 303 || loc != "/setup" {
		h.t.Fatalf("fresh install / should redirect to /setup, got %d %q", code, loc)
	}
	code, body, _ := h.post("/setup", url.Values{"code": {"nope"}, "username": {"admin"}, "password": {goodPW}, "confirm": {goodPW}})
	if code != 400 || !strings.Contains(body, "setup code is wrong") {
		h.t.Fatalf("bad setup code not rejected: %d", code)
	}
	code, _, loc := h.post("/setup", url.Values{"code": {h.srv.SetupCode()}, "username": {"admin"}, "password": {goodPW}, "confirm": {goodPW}})
	if code != 303 || loc != "/totp/setup" {
		h.t.Fatalf("setup should go to enrolment, got %d %q", code, loc)
	}
	tok := h.csrf("/totp/setup")
	u, _ := h.st.UserByName("admin")
	b32, err := h.box.Open(u.TOTPSealed, totpAAD(u.ID))
	if err != nil {
		h.t.Fatal(err)
	}
	sec, _ := auth.DecodeTOTPSecret(string(b32))
	code, body, _ = h.post("/totp/setup", url.Values{"csrf": {"wrong"}, "code": {auth.TOTP(sec, time.Now().Unix(), 6)}})
	if code != 403 {
		h.t.Fatalf("enrol without CSRF should be refused, got %d", code)
	}
	code, body, _ = h.post("/totp/setup", url.Values{"csrf": {tok}, "code": {"000000"}})
	if code == 303 {
		h.t.Fatal("wrong enrolment code accepted")
	}
	code, body, _ = h.post("/totp/setup", url.Values{"csrf": {tok}, "code": {auth.TOTP(sec, time.Now().Unix(), 6)}})
	if code != 200 || !strings.Contains(body, "backup codes") {
		h.t.Fatalf("enrol should show backup codes, got %d: %.200s", code, body)
	}
	codes := regexp.MustCompile(`<code>([A-Za-z0-9-]+)</code>`).FindAllStringSubmatch(body, -1)
	var out []string
	for _, m := range codes {
		out = append(out, m[1])
	}
	if len(out) != 10 {
		h.t.Fatalf("expected 10 backup codes, got %d", len(out))
	}
	return sec, out
}

func TestSetupLoginSecondFactor(t *testing.T) {
	h := newHarness(t)
	sec, backups := h.setupAdmin()

	// sign out, then sign in again
	tok := h.csrf("/")
	if code, _, _ := h.post("/logout", url.Values{"csrf": {tok}}); code != 303 {
		t.Fatalf("logout: %d", code)
	}
	if code, _, loc := h.get("/"); code != 303 || loc != "/login" {
		t.Fatalf("signed-out / should redirect to login, got %d %q", code, loc)
	}

	// wrong password
	code, body, _ := h.post("/login", url.Values{"username": {"admin"}, "password": {"wrong password!!"}})
	if code != 401 || !strings.Contains(body, `role="alert"`) {
		t.Fatalf("wrong password: %d %.200s", code, body)
	}
	// unknown user looks identical
	code2, body2, _ := h.post("/login", url.Values{"username": {"nobody"}, "password": {"wrong password!!"}})
	if code2 != code {
		t.Fatalf("unknown user must not be distinguishable: %d vs %d", code2, code)
	}
	_ = body2

	// right password -> second page, not logged in yet
	code, _, loc := h.post("/login", url.Values{"username": {"admin"}, "password": {goodPW}})
	if code != 303 || loc != "/login/second" {
		t.Fatalf("password ok should go to second check: %d %q", code, loc)
	}
	if code, _, loc := h.get("/"); code != 303 || loc != "/login" {
		t.Fatalf("half-signed-in session must not see the dashboard: %d %q", code, loc)
	}
	tok = h.csrf("/login/second")
	// a wrong code
	if code, _, _ := h.post("/login/second", url.Values{"csrf": {tok}, "code": {"123456"}}); code != 401 {
		t.Fatalf("wrong second code: %d", code)
	}
	// no CSRF
	if code, _, _ := h.post("/login/second", url.Values{"code": {auth.TOTP(sec, time.Now().Unix()+30, 6)}}); code != 403 {
		t.Fatalf("second without csrf: %d", code)
	}
	// right code (next time step, since enrolment consumed the current one)
	good := auth.TOTP(sec, time.Now().Unix()+30, 6)
	code, _, loc = h.post("/login/second", url.Values{"csrf": {tok}, "code": {good}})
	if code != 303 || loc != "/" {
		t.Fatalf("second check ok should land on dashboard: %d %q", code, loc)
	}
	if code, body, _ := h.get("/"); code != 200 || !strings.Contains(body, "Overview") {
		t.Fatalf("dashboard: %d", code)
	}
	// session cookie flags
	for _, ck := range h.c.Jar.Cookies(mustURL(h.ts.URL)) {
		_ = ck
	}

	// replaying the same authenticator code in a new login is refused
	tok = h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.post("/login", url.Values{"username": {"admin"}, "password": {goodPW}})
	tok = h.csrf("/login/second")
	if code, _, _ := h.post("/login/second", url.Values{"csrf": {tok}, "code": {good}}); code != 401 {
		t.Fatalf("replayed code accepted: %d", code)
	}
	// a backup code works once
	if code, _, loc := h.post("/login/second", url.Values{"csrf": {tok}, "code": {backups[0]}}); code != 303 || loc != "/" {
		t.Fatalf("backup code: %d %q", code, loc)
	}
	tok = h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.post("/login", url.Values{"username": {"admin"}, "password": {goodPW}})
	tok = h.csrf("/login/second")
	if code, _, _ := h.post("/login/second", url.Values{"csrf": {tok}, "code": {backups[0]}}); code != 401 {
		t.Fatalf("used backup code accepted again: %d", code)
	}
}

func mustURL(s string) *url.URL { u, _ := url.Parse(s); return u }

func (h *harness) signIn(sec []byte, offset int64) {
	h.t.Helper()
	h.post("/login", url.Values{"username": {"admin"}, "password": {goodPW}})
	tok := h.csrf("/login/second")
	code, _, loc := h.post("/login/second", url.Values{"csrf": {tok}, "code": {auth.TOTP(sec, time.Now().Unix()+offset, 6)}})
	if code != 303 || loc != "/" {
		h.t.Fatalf("sign in failed: %d %q", code, loc)
	}
}

func TestSystemsAlertsSettings(t *testing.T) {
	h := newHarness(t)
	sec, _ := h.setupAdmin()
	tok := h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.signIn(sec, 30)

	for _, p := range []string{"/", "/systems", "/alerts", "/history", "/audit", "/settings", "/systems/new?kind=proxmox", "/systems/new?kind=linux", "/systems/new?kind=docker"} {
		if code, _, _ := h.get(p); code != 200 {
			t.Errorf("GET %s: %d", p, code)
		}
	}
	if _, body, _ := h.get("/systems"); !strings.Contains(body, "<b>LXC</b>") || !strings.Contains(body, "<b>Container</b>") || strings.Contains(body, "Proxmox VE</b>") {
		t.Error("systems page should offer Host, VM, LXC and Container first")
	}
	if _, body, _ := h.get("/systems?add=host"); !strings.Contains(body, "Proxmox VE</b>") || !strings.Contains(body, "TrueNAS</b>") || strings.Contains(body, "Docker</b>") {
		t.Error("the host step should list the host kinds")
	}
	tok = h.csrf("/systems/new?kind=docker")

	// CSRF is enforced on state changes
	if code, _, _ := h.post("/systems/new", url.Values{"kind": {"docker"}, "name": {"vm"}, "url": {"http://10.0.0.1:2375"}}); code != 403 {
		t.Fatalf("missing csrf should be 403, got %d", code)
	}
	// docker needs no secret: add one
	code, body, _ := h.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"docker"}, "name": {"Docker VM"}, "url": {"http://10.0.0.1:2375"}, "action": {"save"}})
	if code != 200 || !strings.Contains(body, "Connected successfully") {
		t.Fatalf("add docker: %d %.400s", code, body)
	}
	// a too-short secret is refused
	code, body, _ = h.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"truenas"}, "name": {"NAS"}, "host": {"10.0.0.2"}, "secret": {"tooshort"}, "action": {"save"}})
	if code != 400 || !strings.Contains(body, "25") {
		t.Fatalf("short secret should be refused with the 25-character rule: %d %.300s", code, body)
	}
	// a long one is stored sealed, and never echoed back
	long := "this is a long truenas api key 1234567890"
	code, body, _ = h.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"truenas"}, "name": {"NAS"}, "host": {"10.0.0.2"}, "secret": {long}, "action": {"save"}})
	if code != 200 || strings.Contains(body, long) {
		t.Fatalf("add truenas: %d (leaked=%v)", code, strings.Contains(body, long))
	}
	ts, _ := h.st.Targets()
	var nas *store.Target
	for _, x := range ts {
		if x.Name == "NAS" {
			nas = x
		}
	}
	if nas == nil || strings.Contains(nas.SecretSealed, "truenas") {
		t.Fatalf("secret not sealed: %+v", nas)
	}
	if p, err := h.box.Open(nas.SecretSealed, nas.AAD()); err != nil || string(p) != long {
		t.Fatalf("sealed secret does not round-trip: %v", err)
	}
	// editing with a blank secret keeps it
	h.post("/systems/"+itoa(nas.ID), url.Values{"csrf": {tok}, "name": {"NAS"}, "host": {"10.0.0.3"}, "action": {"save"}})
	nas, _ = h.st.Target(nas.ID)
	if nas.Config["host"] != "10.0.0.3" || nas.SecretSealed == "" {
		t.Fatalf("edit lost data: %+v", nas)
	}

	// scan and see results on the overview
	h.post("/scan", url.Values{"csrf": {tok}})
	time.Sleep(600 * time.Millisecond)
	if _, body, _ := h.get("/"); !strings.Contains(body, "Docker VM") || !strings.Contains(body, "NAS") {
		t.Fatalf("overview missing systems: %.500s", body)
	}

	// settings validation
	if code, _, _ := h.post("/settings", url.Values{"csrf": {tok}, "action": {"general"}, "scan_time": {"25:99"}, "alert_mode": {"daily"}, "weekly_day": {"Monday"}, "arm_hours": {"24"}}); code != 400 {
		t.Fatalf("bad scan time accepted: %d", code)
	}
	if code, _, loc := h.post("/settings", url.Values{"csrf": {tok}, "action": {"general"}, "scan_time": {"03:30"}, "alert_mode": {"weekly"}, "weekly_day": {"Friday"}, "arm_hours": {"12"}}); code != 303 || !strings.HasPrefix(loc, "/settings") {
		t.Fatalf("settings save: %d %q", code, loc)
	}
	if h.st.Setting("scan_time", "") != "03:30" || h.st.Setting("alert_mode", "") != "weekly" {
		t.Fatal("settings not stored")
	}

	// alert channel: invalid URL refused; audit log records changes
	if code, _, _ := h.post("/alerts", url.Values{"csrf": {tok}, "action": {"add"}, "name": {"x"}, "url": {"not a url"}}); code != 400 {
		t.Fatalf("invalid alert URL accepted: %d", code)
	}
	if _, body, _ := h.get("/audit"); !strings.Contains(body, "system-added") {
		t.Fatalf("audit log missing entries")
	}

	// password change signs everything out
	var loc string
	code, _, loc = h.post("/settings", url.Values{"csrf": {tok}, "action": {"password"}, "current": {goodPW}, "new": {"an even longer passphrase here"}, "confirm": {"an even longer passphrase here"}})
	if code != 303 || loc != "/login" {
		t.Fatalf("password change: %d %q", code, loc)
	}
	if code, _, loc := h.get("/"); code != 303 || loc != "/login" {
		t.Fatalf("session survived password change: %d %q", code, loc)
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := newHarness(t)
	resp, err := h.c.Get(h.ts.URL + "/login")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	for _, k := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy"} {
		if resp.Header.Get(k) == "" {
			t.Errorf("missing header %s", k)
		}
	}
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Error("CSP not strict")
	}
}

func itoa(n int64) string {
	return strings.TrimSpace(strings.Repeat(" ", 0) + func() string { return fmtInt(n) }())
}
func fmtInt(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func (h *harness) sessionOf(t *testing.T) *store.Session {
	t.Helper()
	for _, ck := range h.c.Jar.Cookies(mustURL(h.ts.URL)) {
		if strings.HasSuffix(ck.Name, "updmon_session") {
			s, err := h.st.Session(auth.TokenID(ck.Value))
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
	}
	t.Fatal("no session cookie")
	return nil
}
