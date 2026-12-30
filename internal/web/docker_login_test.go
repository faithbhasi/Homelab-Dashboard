package web

import (
	"context"
	"errors"
	"html"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
)

// Adding a Docker host takes the login of its machine too, so nobody has to find the Credentials popup afterwards.
func TestAddingADockerHostTakesItsLogin(t *testing.T) {
	h := newHarness(t)
	h.setupAdmin()
	h.srv.Runner.Check = runner.RunCheck
	proxy, _ := tenContainers(t)
	addr := hostKeyServer(t)
	pk, err := checks.ScanHostKey(context.Background(), addr)
	if err != nil {
		t.Fatal(err)
	}
	line, fpr := checks.HostKeyLine(pk)
	var used []string
	var refuse error
	h.srv.Sched.Dial = func(_ context.Context, to string, hk ssh.PublicKey, c patch.Cred) (patch.Executor, error) {
		used = append(used, to+" "+c.User+" "+string(c.Password))
		if string(hk.Marshal()) != string(pk.Marshal()) {
			t.Error("another host key")
		}
		return cmdExec(func(string) (string, error) { return "", nil }), refuse
	}
	form := func(more ...string) url.Values {
		v := dockerForm(h.csrf("/systems"), proxy.URL)
		v.Set("host_addr", addr)
		for i := 0; i < len(more); i += 2 {
			v.Set(more[i], more[i+1])
		}
		return v
	}
	none := func(why string) {
		t.Helper()
		if ts, _ := h.st.Targets(); len(ts) != 0 {
			t.Fatal("saved although " + why)
		}
	}

	_, b, _ := h.post("/systems/new", form("ssh_user", "guest"))
	has(t, html.UnescapeString(b), `name="ssh_password"`, `value="guest"`, fpr, `name="trust"`)
	none("this was only a look")

	const pw = "made-up-pass"
	login := []string{"picked", "1", "ssh_user", "guest", "ssh_password", pw}
	c, b, _ := h.post("/systems/new", form(login...))
	if c != 400 || len(used) != 0 || strings.Contains(b, pw) {
		t.Fatalf("the machine was not confirmed: %d %v", c, used)
	}
	has(t, html.UnescapeString(b), `name="picked"`, fpr) // still in the same step
	none("the machine was not confirmed")

	login = append(login, "trust", fpr)
	h.askFor(askSaveLogin)
	if c, _, _ := h.post("/systems/new", form(login...)); c == 200 || len(used) != 0 {
		t.Fatalf("saving a login asks for the password and a code: %d %v", c, used)
	}
	none("no code was given")
	h.askFor()

	refuse = errors.New("ssh: unable to authenticate")
	if c, b, _ = h.post("/systems/new", form(login...)); c != 400 || strings.Contains(b, pw) {
		t.Fatalf("a refused login: %d", c)
	}
	none("the login was refused")

	refuse = nil
	if c, b, _ = h.post("/systems/new", form(login...)); c != 200 || strings.Contains(b, pw) {
		t.Fatalf("%d", c)
	}
	ts, _ := h.st.Targets()
	if len(ts) != 1 || ts[0].Config["patch_addr"] != addr || ts[0].Config["patch_host_key"] != line || h.srv.storedUser(ts[0].ID) != "guest" {
		t.Fatalf("%+v", ts)
	}
	has(t, b, "Saved login: <b>guest</b>")
}

// The login stays optional, also when the machine has no SSH.
func TestAddingADockerHostWithoutALogin(t *testing.T) {
	h := newHarness(t)
	h.setupAdmin()
	h.srv.Runner.Check = runner.RunCheck
	proxy, _ := tenContainers(t)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	gone := ln.Addr().String()
	ln.Close()
	f := dockerForm(h.csrf("/systems"), proxy.URL)
	f.Set("host_addr", gone)
	_, b, _ := h.post("/systems/new", f)
	has(t, b, "Found", `name="ssh_user"`)
	if strings.Contains(b, `name="ssh_password"`) {
		t.Error("asks for a password that cannot go anywhere")
	}
	f.Set("picked", "1")
	c, _, _ := h.post("/systems/new", f)
	if ts, _ := h.st.Targets(); c != 200 || len(ts) != 1 || h.srv.storedUser(ts[0].ID) != "" {
		t.Fatalf("%d %+v", c, ts)
	}
}

// "Up to date" may only stand on a Docker host when the machine itself was looked at too.
func TestADockerHostThatWasNotLookedAtIsNotUpToDate(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.h.askFor()
	e.h.srv.Runner.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		return checks.Result{Checked: time.Now(), Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}}}
	}
	var derr error
	apt := "Listing...\n"
	e.h.srv.Sched.Dial = func(context.Context, string, ssh.PublicKey, patch.Cred) (patch.Executor, error) {
		return cmdExec(func(c string) (string, error) {
			if strings.Contains(c, "'apt'") {
				if apt == "" {
					return "refused\n", errors.New("exit 1")
				}
				return apt, nil
			}
			return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 9 5 4 5% /\n/dev/sda1 9 5 4 5% /\n", errors.New("exit 1")
		}), derr
	}
	look := func(why string, unread bool) {
		t.Helper()
		if _, err := e.h.srv.Runner.ScanOne(context.Background(), "admin", e.id); err != nil {
			t.Fatal(err)
		}
		cs, _ := e.h.srv.cards()
		g := e.h.srv.buildSystems(cs, nil)
		if got := g[0].Host.UpdKind; (got == "unread") != unread {
			t.Errorf("%s: %q", why, got)
		}
		for _, r := range g[0].Children {
			if r.UpdKind == "unread" {
				t.Errorf("%s: a container is looked at through the proxy", why)
			}
		}
		if hv := e.h.srv.healthView(g); (hv.Unknown == 1) != unread {
			t.Errorf("%s: health %+v", why, hv)
		}
		for _, p := range []string{"/systems", "/automation"} {
			if _, b, _ := e.h.get(p); strings.Contains(b, "System not checked") != unread {
				t.Errorf("%s: %s", why, p)
			}
		}
	}
	look("no login", true)
	e.saveLogin(t, "faith")
	look("looked at, nothing waits", false)
	apt = ""
	look("the list could not be read", true)
	apt, derr = "Listing...\n", errors.New("ssh: unable to authenticate")
	look("the login was refused", true)
}
