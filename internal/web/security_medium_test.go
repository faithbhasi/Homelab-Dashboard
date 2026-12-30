package web

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

func TestAStrangerCannotLockOutAKnownBrowser(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	h.post("/logout", url.Values{"csrf": {h.csrf("/")}})
	stranger := func(name, pw string) int {
		resp, err := http.PostForm(h.ts.URL+"/login", url.Values{"username": {name}, "password": {pw}})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for range 12 {
		h.srv.byIP.Reset("127.0.0.1")
		stranger("admin", "wrong password!!")
		stranger("ctl:admin", "wrong password!!")
		stranger("2fa:admin", "wrong password!!")
	}
	for range 9 { // and the address as well: behind a proxy everyone may share one
		stranger("someone", "wrong password!!")
	}
	if c := stranger("admin", goodPW); c != 429 {
		t.Fatalf("an unknown browser must be locked out: %d", c)
	}
	if err := h.srv.byUser.Allow("ctl:admin"); err != nil {
		t.Error("a made-up user name locked the confirmation of actions")
	}
	if c, _, loc := h.post("/login", url.Values{"username": {"admin"}, "password": {goodPW}}); c != 303 || loc != "/login/second" {
		t.Fatalf("a browser that signed in before is locked out: %d %s", c, loc)
	}
	if c, _, loc := h.post("/login/second", url.Values{"csrf": {h.csrf("/login/second")}, "code": {auth.TOTP(sec, time.Now().Unix(), 6)}}); c != 303 || loc != "/" {
		t.Fatalf("second step: %d %s", c, loc)
	}
	h.post("/logout", url.Values{"csrf": {h.csrf("/")}})
	last := 0
	for range 12 {
		last, _, _ = h.post("/login", url.Values{"username": {"admin"}, "password": {"wrong password!!"}})
	}
	if last != 429 {
		t.Errorf("a known browser has a limit too: %d", last)
	}
}

func TestOneSSOConfirmationCoversOneAction(t *testing.T) {
	h := newHarness(t)
	h.login()
	id := h.me().ID
	h.srv.Store.SetSessionExtra(id, reauthPrefix+itoa(time.Now().Unix()))
	const n = 20
	var all [n]*Sess
	for i := range all { // every request read the session before the first one used the confirmation
		ss, err := h.st.Session(id)
		if err != nil {
			t.Fatal(err)
		}
		all[i] = &Sess{User: &store.User{Name: "oidc:me"}, S: ss}
	}
	refused := atOnce(n, func(i int) int {
		if code, _ := h.srv.stepUpSSO(all[i], "test"); code == 0 {
			return http.StatusTooManyRequests // not counted by atOnce
		}
		return 403
	})
	if refused != n-1 {
		t.Fatalf("one confirmation approved %d actions", n-refused)
	}
}

func TestRestoreWarnsAboutAFileItCannotVerify(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	tok := h.csrf("/settings")
	staged := filepath.Join(h.srv.DataDir, store.RestoreFile)
	c, body, _ := h.post("/settings", h.stepVals(sec, tok, 0, url.Values{"action": {"download"}}))
	if c != 200 || !strings.HasPrefix(body, "SQLite format 3") {
		t.Fatalf("download: %d", c)
	}
	file := filepath.Join(t.TempDir(), "b.db")
	os.WriteFile(file, []byte(body), 0o600)
	st, err := store.Open(file) // the manual way in docs/upgrading.md must keep working
	if err != nil {
		t.Fatalf("a downloaded backup must stay a normal database: %v", err)
	}
	st.SetSetting("ui_title", "Changed by a stranger")
	if !st.Healthy() {
		t.Error("damaged")
	}
	st.Close()
	changed, _ := os.ReadFile(file)
	send := func(b []byte, extra map[string]string) (int, string) {
		h.srv.byUser.Reset("ctl:admin")
		f := map[string]string{}
		for k, v := range h.stepVals(sec, tok, 0, nil) {
			f[k] = v[0]
		}
		for k, v := range extra {
			f[k] = v
		}
		os.Remove(staged)
		return h.multipart("/settings/restore", f, map[string][]byte{"backup": b})
	}
	if c, b := send(changed, nil); c != 400 || !strings.Contains(b, "cannot tell") || !strings.Contains(b, `name="unverified"`) {
		t.Errorf("a changed file: %d", c)
	}
	if _, err := os.Stat(staged); err == nil {
		t.Error("a changed file was accepted without a warning")
	}
	if c, _ := send(changed, map[string]string{"unverified": "1"}); c != 200 {
		t.Errorf("after the warning: %d", c)
	}
	h.st.CreateSession(store.Session{ID: "x", UserID: 1, Stage: "full", CSRF: "x", Expires: time.Now().Add(time.Hour)})
	if c, _ := send([]byte(body), nil); c != 200 {
		t.Errorf("the file as downloaded: %d", c)
	}
	dir := t.TempDir()
	if _, err := h.st.BackupDaily(dir, time.Now()); err != nil {
		t.Fatal(err)
	}
	daily, _ := os.ReadFile(filepath.Join(dir, store.BackupName(time.Now())))
	if c, _ := send(daily, nil); c != 200 {
		t.Errorf("a daily copy: %d", c)
	}
}

func TestASnapshotTokenCanBeErasedAtItsProxmoxSystem(t *testing.T) {
	h := newHarness(t)
	h.login()
	pid, _ := h.st.CreateTarget("pve", "proxmox", map[string]string{"url": "https://192.0.2.9:8006"})
	key := sched.SnapshotCredKey(pid)
	h.st.SetCred(key, "sealed") // stored through a guest that is no longer linked
	path := "/systems/" + itoa(pid)
	if _, b, _ := h.get(path + "/updates"); !strings.Contains(b, path+"/snapshot-token") {
		t.Error("the Proxmox system does not offer to erase the token")
	}
	if c, _, _ := h.post(path+"/snapshot-token", url.Values{"csrf": {h.csrf("/")}, "action": {"remove"}}); c != 303 || h.st.Cred(key) != "" {
		t.Errorf("not erased: %d", c)
	}
}

func TestPicturesAndStylesOfAPageAreNotActivity(t *testing.T) {
	h := newHarness(t)
	h.login()
	for _, p := range []string{"/board.css", "/board/img/logo", "/logos/1"} {
		old := time.Now().Add(-20 * time.Minute).Truncate(time.Second)
		h.st.TouchSession(h.me().ID, old)
		h.getWith(p, nil)
		if !h.me().LastSeen.Equal(old) {
			t.Errorf("%s keeps the session alive, so a page that reloads itself without JavaScript never signs out", p)
		}
	}
}

func TestRestoreKeepsTheSignInOfToday(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.st.SetUserBackup(1, []string{"old"})
	h.st.SetSetting(settingSummarySHA, "old token")
	file, out := filepath.Join(t.TempDir(), "b.db"), filepath.Join(t.TempDir(), "out.db")
	if err := h.st.Backup(file); err != nil {
		t.Fatal(err)
	}
	h.st.SetUserPassword(1, []byte("new salt"), []byte("new hash"), 7, 8)
	h.st.SetUserTOTP(1, "new authenticator", true, []string{"new"})
	h.st.SetSetting(settingSummarySHA, "")
	me, _ := h.st.UserByID(1)
	if err := prepareRestore(file, out, "admin", me, h.st); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, _ := st.UserByID(1)
	if string(u.Hash) != "new hash" || string(u.Salt) != "new salt" || u.MemKiB != 7 || u.Iters != 8 || u.TOTPSealed != "new authenticator" || !u.TOTPConfirmed || strings.Join(u.BackupHashes, ",") != "new" {
		t.Errorf("a password, authenticator or backup code that was replaced works again: %+v", u)
	}
	if st.Setting(settingSummarySHA, "") != "" {
		t.Error("a revoked summary token works again")
	}
}

func TestLayoutAndDisplayActionsAreRateLimited(t *testing.T) {
	h := newHarness(t)
	h.login()
	tok := h.csrf("/")
	v := url.Values{"csrf": {tok}}
	h.post("/board/lock", v)
	h.post("/board/lock", v)
	for range 200 {
		h.srv.acts.Fail("act:admin")
	}
	for _, p := range []string{"/settings/appearance", "/board/layout", "/board/import", "/board/add", "/board/preset", "/board/lock", "/board/widget/x", "/board/widget/x/duplicate", "/board/widget/x/remove", "/apps", "/apps/order", "/tiles/choose", "/theme", "/nav", "/start/dismiss", "/logos"} {
		if c, _, _ := h.post(p, v); c != 429 {
			t.Errorf("%s: %d, want 429", p, c)
		}
	}
	if c, _, _ := h.post("/alive", v); c != 200 {
		t.Errorf("Stay signed in must keep working: %d", c)
	}
	if c, _, _ := h.post("/logout", v); c != 303 {
		t.Errorf("signing out must keep working: %d", c)
	}
}

func TestActionsSentAtOnceAreCountedOneByOne(t *testing.T) {
	h := newHarness(t)
	u := &store.User{Name: "admin"}
	if got := atOnce(400, func(int) int { c, _ := h.srv.act(nil, &Sess{User: u, S: &store.Session{}}); return c }); got > 120 {
		t.Errorf("%d actions passed, the limit is 120", got)
	}
}
