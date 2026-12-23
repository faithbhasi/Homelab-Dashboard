package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/patch"
)

// The user name is remembered each time it is typed, also when the sign-in then fails. The password never is.
func TestATypedUserNameIsRememberedEvenWhenTheUpdateFails(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.h.srv.Sched.Dial = func(context.Context, string, ssh.PublicKey, patch.Cred) (patch.Executor, error) {
		return nil, errors.New("connection refused")
	}
	id := itoa(e.id)
	run := func(user string) (int, string) {
		c, b, _ := e.h.post(e.preview(t, url.Values{"item": {"c:web"}})+"/run", url.Values{"csrf": {e.tok}, "when": {"now"}, "ssh_user_" + id: {user}, "ssh_password_" + id: {"hunter2-secret"}})
		return c, b
	}
	c, page := run("faith")
	if c != 502 || !strings.Contains(page, `name="ssh_user_`+id+`" value="faith"`) {
		t.Fatalf("%d: the dialog must keep the typed name after an error", c)
	}
	_, page, _ = e.h.get(e.preview(t, url.Values{"item": {"c:web"}}))
	if !strings.Contains(page, `name="ssh_user_`+id+`" value="faith"`) || strings.Contains(page, "hunter2-secret") {
		t.Fatal("next time the name is filled in and the password is empty")
	}
	run("sam") // every time: the newest one replaces the last
	run("not a; name")
	for _, p := range []string{e.preview(t, url.Values{"item": {"c:web"}}), e.creds(), "/systems/" + id + "/updates", "/systems/" + id + "/power/reboot"} {
		if _, page, _ = e.h.get(p); !strings.Contains(page, `value="sam"`) {
			t.Errorf("%s does not offer the last typed name", p)
		}
	}
}

func TestTheCredentialsPopupRemembersTheTypedName(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.saveLogin(t, "faith")
	e.h.post(e.creds(), url.Values{"csrf": {e.tok}, "action": {"login-test"}, "ssh_user": {"sam"}, "ssh_password": {"pw"}})
	_, page, _ := e.h.get(e.creds())
	if !strings.Contains(page, `name="ssh_user" value="sam"`) || !strings.Contains(page, "Saved login: <b>faith</b>") {
		t.Fatal("the last typed name is offered, and the saved login is still the saved one")
	}
}

func TestARemovedSystemTakesItsUserNameWithIt(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.saveLogin(t, "faith")
	e.h.post("/systems/"+itoa(e.id)+"/delete", url.Values{"csrf": {e.tok}, "confirm": {"1"}})
	if u := e.h.st.Setting("ssh_user:"+itoa(e.id), ""); u != "" {
		t.Fatalf("%q is left for the next system with this id", u)
	}
}
