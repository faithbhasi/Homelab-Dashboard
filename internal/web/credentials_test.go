package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

func TestCredentialsPage(t *testing.T) {
	h := newHarness(t)
	sec, _ := h.setupAdmin()
	tok := h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.signIn(sec, 30)
	tok = h.csrf("/settings/credentials")

	oldKey := "this is the old truenas api key 12345"
	newKey := "this is the NEW truenas api key 67890"
	id, _ := h.st.CreateTarget("NAS", "truenas", map[string]string{"host": "10.0.0.2"})
	tg, _ := h.st.Target(id)
	h.st.SetTargetSecret(id, h.box.Seal([]byte(oldKey), tg.AAD()))
	dkr, _ := h.st.CreateTarget("Docker VM", "docker", map[string]string{"url": "http://10.0.0.1:2375"})
	_ = dkr

	// the page lists both, with least-privilege text, and never shows a secret
	code, body, _ := h.get("/settings/credentials")
	if code != 200 || !strings.Contains(body, "NAS") || !strings.Contains(body, "System Update Read") || !strings.Contains(body, "no credential needed") {
		t.Fatalf("credentials page: %d", code)
	}
	if strings.Contains(body, oldKey) {
		t.Fatal("a stored secret was shown")
	}
	if !strings.Contains(body, "last changed") {
		t.Fatal("last-changed date missing")
	}

	// a credential that works is replaced; a failing one is not
	var tried string
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		tried = string(secret)
		if strings.Contains(tried, "NEW") {
			return checks.Result{System: kind}
		}
		if strings.Contains(tried, "BAD") {
			return checks.Result{System: kind, Err: errors.New("401 unauthorized")}
		}
		return checks.Result{System: kind}
	}
	badKey := "this is a BAD truenas api key 00000"
	code, body, _ = h.post("/credentials/"+itoa(id)+"/rotate", url.Values{"csrf": {tok}, "secret": {badKey}})
	if code != 400 || !strings.Contains(body, "nothing was changed") {
		t.Fatalf("failing credential should be refused: %d", code)
	}
	tg, _ = h.st.Target(id)
	if p, _ := h.box.Open(tg.SecretSealed, tg.AAD()); string(p) != oldKey {
		t.Fatal("old credential was replaced by one that failed its test")
	}
	if code, _, _ := h.post("/credentials/"+itoa(id)+"/rotate", url.Values{"csrf": {tok}, "secret": {""}}); code != 400 {
		t.Fatalf("empty secret accepted: %d", code)
	}
	if code, _, _ := h.post("/credentials/"+itoa(id)+"/rotate", url.Values{"secret": {newKey}}); code != 403 {
		t.Fatalf("rotate without csrf: %d", code)
	}
	before := tg.SecretChanged
	time.Sleep(1100 * time.Millisecond)
	code, _, loc := h.post("/credentials/"+itoa(id)+"/rotate", url.Values{"csrf": {tok}, "secret": {newKey}})
	if code != 303 || !strings.HasPrefix(loc, "/settings/credentials") {
		t.Fatalf("rotate: %d %q", code, loc)
	}
	tg, _ = h.st.Target(id)
	if p, _ := h.box.Open(tg.SecretSealed, tg.AAD()); string(p) != newKey {
		t.Fatal("new credential not stored")
	}
	if !tg.SecretChanged.After(before) {
		t.Fatalf("changed date not updated: %v -> %v", before, tg.SecretChanged)
	}

	// test now uses the stored credential
	code, body, _ = h.post("/credentials/"+itoa(id)+"/test", url.Values{"csrf": {tok}})
	if code != 200 || !strings.Contains(body, "Works.") || !strings.Contains(tried, "NEW") {
		t.Fatalf("test now: %d tried=%q", code, tried)
	}
	// docker has no credential to rotate
	if code, _, _ := h.post("/credentials/"+itoa(dkr)+"/rotate", url.Values{"csrf": {tok}, "secret": {newKey}}); code != 400 {
		t.Fatalf("rotating a credential-less system: %d", code)
	}
	if _, body, _ := h.get("/settings/audit"); !strings.Contains(body, "credential-rotated") || !strings.Contains(body, "credential-tested") {
		t.Fatal("audit log missing credential actions")
	}
}

// A token pasted from a terminal or a password manager usually ends in a newline. Adding a system
// trims it; rotating must too, or the stored token is one the target will never accept.
func TestRotateTrimsAPastedToken(t *testing.T) {
	h := newHarness(t)
	sec, _ := h.setupAdmin()
	tok := h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.signIn(sec, 30)
	tok = h.csrf("/settings/credentials")
	id, _ := h.st.CreateTarget("NAS", "truenas", map[string]string{"host": "10.0.0.2"})
	tg, _ := h.st.Target(id)
	h.st.SetTargetSecret(id, h.box.Seal([]byte("the old api key goes in here 123"), tg.AAD()))
	var tried string
	h.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		tried = string(secret)
		return checks.Result{System: kind}
	}
	fresh := "the brand new api key for the nas 999"
	code, _, _ := h.post("/credentials/"+itoa(id)+"/rotate", url.Values{"csrf": {tok}, "secret": {"  " + fresh + " \r\n"}})
	if code != 303 {
		t.Fatalf("rotate: %d", code)
	}
	tg, _ = h.st.Target(id)
	got, err := h.box.Open(tg.SecretSealed, tg.AAD())
	if err != nil || string(got) != fresh || tried != fresh {
		t.Fatalf("stored %q, tested %q (err %v), want %q", got, tried, err, fresh)
	}
}
