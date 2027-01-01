package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/lighthouse/internal/patch"
)

// A refused password is either the typed or the saved one, and the dialog says which.
func TestARefusedPasswordSaysWhichOneItWas(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.h.srv.Sched.Dial = func(context.Context, string, ssh.PublicKey, patch.Cred) (patch.Executor, error) {
		return nil, patch.ErrPassword{User: "faith", Err: errors.New("ssh: unable to authenticate")}
	}
	run := func(v url.Values) string {
		t.Helper()
		v.Set("csrf", e.tok)
		v.Set("when", "now")
		code, page, _ := e.h.post(e.preview(t, url.Values{"item": {"c:web"}})+"/run", v)
		if code != 502 || !strings.Contains(page, "Nothing was started.") || strings.Contains(page, "journalctl") {
			t.Fatalf("%d", code)
		}
		return page
	}
	id := itoa(e.id)
	page := run(url.Values{"ssh_user_" + id: {"faith"}, "ssh_password_" + id: {"wrong"}})
	has(t, page, "VM refused the password you typed for user faith (5 characters)", "not the one for Lighthouse")
	e.saveLogin(t, "faith")
	page = run(url.Values{})
	has(t, page, "VM refused the saved password of user faith", "tick Save this login")
	if strings.Contains(page, "you typed") {
		t.Error("says a saved password was typed")
	}
}
