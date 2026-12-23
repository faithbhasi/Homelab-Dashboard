package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// me is the stored session of the signed-in test browser.
func (h *harness) me() store.Session {
	h.t.Helper()
	for _, x := range h.st.Sessions() {
		u, _ := url.Parse(h.ts.URL)
		for _, c := range h.c.Jar.Cookies(u) {
			if auth.TokenID(c.Value) == x.ID {
				return x
			}
		}
	}
	h.t.Fatal("not signed in")
	return store.Session{}
}

func (h *harness) getWith(path string, hd map[string]string) int {
	r, _ := http.NewRequest("GET", h.ts.URL+path, nil)
	for k, v := range hd {
		r.Header.Set(k, v)
	}
	resp, err := h.c.Do(r)
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestIdleSessionEnds(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.st.TouchSession(h.me().ID, time.Now().Add(-29*time.Minute))
	if c := h.getWith("/systems", nil); c != 200 {
		t.Fatalf("29 minutes idle: %d", c)
	}
	h.st.TouchSession(h.me().ID, time.Now().Add(-31*time.Minute))
	if c, _, loc := h.get("/systems"); c != 303 || loc != "/login" {
		t.Fatalf("31 minutes idle: %d %q", c, loc)
	}
	if len(h.st.Sessions()) != 0 {
		t.Error("an idle session must be gone from the database")
	}
}

func TestIdleNeverKeepsTheSession(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.st.SetSetting("idle_minutes", "0")
	h.st.TouchSession(h.me().ID, time.Now().Add(-9*time.Hour))
	if c := h.getWith("/systems", nil); c != 200 {
		t.Fatalf("never: %d", c)
	}
}

func TestOnlyRealUseCountsAsActivity(t *testing.T) {
	h := newHarness(t)
	h.login()
	tok := h.csrf("/")
	old := time.Now().Add(-20 * time.Minute).Truncate(time.Second)
	touched := func(do func()) bool {
		h.st.TouchSession(h.me().ID, old)
		do()
		return !h.me().LastSeen.Equal(old)
	}
	if touched(func() { h.getWith("/systems", map[string]string{"X-Live": "1"}) }) {
		t.Error("the page fetching itself is not activity")
	}
	if touched(func() { h.getWith("/systems?auto=1", nil) }) {
		t.Error("the refresh without JavaScript is not activity")
	}
	if touched(func() { h.getWith("/alive", nil) }) {
		t.Error("asking how long is left is not activity")
	}
	if !touched(func() { h.getWith("/systems", nil) }) {
		t.Error("opening a page is activity")
	}
	if !touched(func() { h.post("/alive", url.Values{"csrf": {tok}}) }) {
		t.Error("Stay signed in is activity")
	}
	h.st.TouchSession(h.me().ID, old)
	if _, b, _ := h.get("/alive"); !strings.Contains(b, `"left":6`) && !strings.Contains(b, `"left":5`) { // about 600 seconds
		t.Errorf("alive: %s", b)
	}
}

func TestLongerSessionLimitsNeedACode(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	h.askFor()
	tok := h.csrf("/")
	f := func(idle, hours string) url.Values {
		return url.Values{"csrf": {tok}, "action": {"session"}, "idle_minutes": {idle}, "session_hours": {hours}}
	}
	for _, c := range []struct {
		idle, hours string
		want        int
	}{{"15", "12", 303}, {"30", "12", 401}, {"0", "12", 401}, {"15", "13", 401}, {"15", "8", 303}, {"17", "8", 400}, {"15", "169", 400}} {
		if got, _, _ := h.post("/settings", f(c.idle, c.hours)); got != c.want {
			t.Errorf("idle %s, %s hours: %d, want %d", c.idle, c.hours, got, c.want)
		}
	}
	if c, _, _ := h.post("/settings", h.stepVals(sec, tok, 30, f("0", "24"))); c != 303 || h.st.Setting("idle_minutes", "") != "0" {
		t.Errorf("with a code: %d", c)
	}
	// the old General form cannot change it any more
	h.post("/settings", url.Values{"csrf": {tok}, "action": {"general"}, "group": {"limits"}, "live_every": {"60"}, "arm_hours": {"24"}, "hold_days": {"7"}, "session_hours": {"168"}})
	if v := h.st.Setting("session_hours", ""); v != "24" {
		t.Errorf("session_hours = %s", v)
	}
}

func TestSignInActivityIsRecorded(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.post("/logout", url.Values{"csrf": {h.csrf("/")}})
	h.post("/login", url.Values{"username": {"admin"}, "password": {"wrong wrong wrong"}})
	h.post("/login", url.Values{"username": {"hunter2 hunter2"}, "password": {""}})
	rows, _ := h.st.Signins(10)
	if len(rows) != 4 || !rows[2].OK || rows[1].OK || rows[1].User != "admin" || rows[1].IP == "" || rows[1].Result != "Wrong password" {
		t.Fatalf("%+v", rows)
	}
	if rows[0].User != "unknown name" {
		t.Error("a name nobody has may be a mistyped password: it must not be kept")
	}
	a, _ := h.st.AuditList(20)
	for _, x := range a {
		if strings.Contains(x.Detail, "hunter2") {
			t.Error("the audit log keeps it too")
		}
	}
	for i := 0; i < 10; i++ {
		h.post("/login", url.Values{"username": {"admin"}, "password": {"wrong wrong wrong"}})
	}
	rows, _ = h.st.Signins(50)
	locked := false
	for _, x := range rows {
		locked = locked || x.Result == "Locked out"
	}
	if !locked {
		t.Error("the lockout is missing")
	}
}

func TestDevicesCanBeSignedOut(t *testing.T) {
	h := newHarness(t)
	h.login()
	tok := h.csrf("/")
	u, _ := h.st.UserByName("admin")
	add := func(id string) {
		h.st.CreateSession(store.Session{ID: id, UserID: u.ID, Stage: "full", CSRF: "x", Expires: time.Now().Add(time.Hour), IP: "192.0.2.7", UA: "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"})
	}
	add("aaaaaaaaaaaaaaaaaaaa")
	add("bbbbbbbbbbbbbbbbbbbb")
	_, page, _ := h.get("/settings/security?s=activity")
	for _, w := range []string{"Firefox on Linux", "192.0.2.7", "This device", "Sign out all others"} {
		if !strings.Contains(page, w) {
			t.Errorf("page lacks %q", w)
		}
	}
	if strings.Contains(page, h.me().ID) {
		t.Error("the page must not carry a whole session id")
	}
	h.post("/settings", url.Values{"csrf": {tok}, "action": {"signout"}, "device": {"aaaaaaaaaaaa"}})
	if n := len(h.st.Sessions()); n != 2 {
		t.Fatalf("after one sign-out: %d sessions", n)
	}
	h.post("/settings", url.Values{"csrf": {tok}, "action": {"signoutothers"}})
	if n := len(h.st.Sessions()); n != 1 {
		t.Fatalf("after signing out the others: %d sessions", n)
	}
	h.me()
}

func TestChangingTheAccountNeedsPasswordAndCodeWhateverTheSwitches(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.askFor()
	tok := h.csrf("/")
	for _, a := range []string{"password", "backup", "download", "newtotp", "second"} {
		h.srv.byUser.Reset("ctl:admin")
		h.srv.byIP.Reset("127.0.0.1")
		v := url.Values{"csrf": {tok}, "action": {a}, "lh_password": {goodPW}, "new": {"another long password"}, "confirm": {"another long password"}, "second": {"totp"}}
		if c, _, _ := h.post("/settings", v); c != 401 {
			t.Errorf("%s with the password only: %d", a, c)
		}
	}
}

func TestNewAuthenticator(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	tok := h.csrf("/")
	u, _ := h.st.UserByName("admin")
	h.st.CreateSession(store.Session{ID: "other", UserID: u.ID, Stage: "full", CSRF: "x", Expires: time.Now().Add(time.Hour)})
	c, page, _ := h.post("/settings", h.stepVals(sec, tok, 30, url.Values{"action": {"newtotp"}}))
	i := strings.Index(page, `class="secretkey">`)
	if c != 200 || i < 0 {
		t.Fatalf("start: %d", c)
	}
	b32 := page[i+len(`class="secretkey">`):]
	b32 = strings.ReplaceAll(b32[:strings.Index(b32, "<")], " ", "")
	key, err := auth.DecodeTOTPSecret(b32)
	if err != nil {
		t.Fatal(err)
	}
	if c, _, _ := h.post("/settings", url.Values{"csrf": {tok}, "action": {"confirmtotp"}, "newcode": {"000000"}}); c != 400 {
		t.Fatalf("a wrong code: %d", c)
	}
	if v, _ := h.st.UserByName("admin"); v.TOTPSealed != u.TOTPSealed {
		t.Fatal("the old authenticator must keep working until the new one is confirmed")
	}
	if c, _, _ := h.post("/settings", url.Values{"csrf": {tok}, "action": {"confirmtotp"}, "newcode": {auth.TOTP(key, time.Now().Unix(), 6)}}); c != 303 {
		t.Fatalf("confirm: %d", c)
	}
	v, _ := h.st.UserByName("admin")
	got, _ := h.box.Open(v.TOTPSealed, totpAAD(u.ID))
	if string(got) != b32 || !v.TOTPConfirmed || len(v.BackupHashes) != len(u.BackupHashes) {
		t.Error("the new secret must be stored and the backup codes kept")
	}
	if len(h.st.Sessions()) != 1 {
		t.Error("other devices must be signed out")
	}
}

func TestUpgradeNoticeShowsOnce(t *testing.T) {
	h := newHarness(t)
	h.login()
	if _, b, _ := h.get("/"); strings.Contains(b, "secnotice") {
		t.Error("a fresh install needs no notice")
	}
	h.st.SetSetting("security_notice", "") // as a database from before the switches
	if _, err := New(h.st, h.box, h.srv.Runner, h.srv.Vault, "test"); err != nil {
		t.Fatal(err)
	}
	_, b, _ := h.get("/")
	if !strings.Contains(b, "secnotice") || !strings.Contains(b, "/settings/security") {
		t.Fatal("no notice after an upgrade")
	}
	h.post("/settings", url.Values{"csrf": {h.csrf("/")}, "action": {"noticeok"}})
	if _, b, _ := h.get("/"); strings.Contains(b, "secnotice") {
		t.Error("the notice must stay away")
	}
}
