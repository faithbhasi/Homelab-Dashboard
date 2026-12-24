package web

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

// Every kind Lighthouse can update offers its update login where the system is added and where it is edited.
func TestEverySystemFormHasItsUpdateLogin(t *testing.T) {
	h := newHarness(t)
	h.login()
	for _, sp := range specList {
		_, add, _ := h.get("/systems/new?kind=" + sp.Kind)
		id, err := h.st.CreateTarget("sys "+sp.Kind, sp.Kind, map[string]string{"url": "http://192.0.2.9:1", "addr": "192.0.2.9", "host": "192.0.2.9", "mode": "manual"})
		if err != nil {
			t.Fatal(err)
		}
		_, edit, _ := h.get("/systems/" + itoa(id))
		ssh := patchable[sp.Kind] && sp.Kind != "homeassistant"
		if got := strings.Contains(add, `name="ssh_user"`); got != ssh {
			t.Errorf("%s: SSH user when adding: %v", sp.Kind, got)
		}
		if sp.Kind == "homeassistant" && !strings.Contains(add, "pdate token") {
			t.Error("adding Home Assistant says that installing needs an update token")
		}
		if got := strings.Contains(edit, `name="ssh_user"`) && strings.Contains(edit, "Update login"); got != patchable[sp.Kind] {
			t.Errorf("%s: update login when editing: %v", sp.Kind, got)
		}
	}
}

func dockerAdd(tok string, more ...string) url.Values {
	v := url.Values{"csrf": {tok}, "kind": {"docker"}, "name": {"VM"}, "url": {"http://192.0.2.9:2375"}, "host_addr": {"192.0.2.9"}, "stats": {"1"}, "action": {"save"}}
	for i := 0; i < len(more); i += 2 {
		v.Set(more[i], more[i+1])
	}
	return v
}

func TestTheSSHUserTypedWhenAddingIsKept(t *testing.T) {
	h := newHarness(t)
	h.login()
	tok := h.csrf("/systems")
	if c, b, _ := h.post("/systems/new", dockerAdd(tok, "ssh_user", "no spaces; please")); c != 400 || !strings.Contains(b, "SSH user") {
		t.Fatalf("a bad name is refused before anything is saved: %d", c)
	}
	if ts, _ := h.st.Targets(); len(ts) != 0 {
		t.Fatal("saved anyway")
	}
	c, b, _ := h.post("/systems/new", dockerAdd(tok, "ssh_user", "guest"))
	ts, _ := h.st.Targets()
	if c != 200 || len(ts) != 1 || h.srv.lastUser(ts[0].ID) != "guest" || ts[0].Config["ssh_user"] != "" {
		t.Fatalf("%d %+v", c, ts)
	}
	if !strings.Contains(b, `name="ssh_user" value="guest"`) || !strings.Contains(b, `action="/systems/`+itoa(ts[0].ID)+`/credentials"`) {
		t.Fatal("the next step, confirming the machine and the password, is on the same page")
	}
}

func TestAnAddressWithoutItsPortIsCompletedOrExplained(t *testing.T) {
	for _, c := range [][3]string{
		{"docker", "10.0.3.40", "http://10.0.3.40:2375"}, {"docker", "docker-proxy:2375", "http://docker-proxy:2375"},
		{"docker", "https://10.0.3.40", "https://10.0.3.40"}, {"proxmox", "10.0.2.10", "https://10.0.2.10:8006"},
		{"homeassistant", "10.0.3.30", "http://10.0.3.30:8123"}, {"homeassistant", "ha.example.com/x", "http://ha.example.com/x"},
		{"docker", "fd00::1", "http://[fd00::1]:2375"}, {"docker", "", ""},
	} {
		if got := fullURL(c[0], c[1]); got != c[2] {
			t.Errorf("%s %q: %q", c[0], c[1], got)
		}
	}
	h := newHarness(t)
	h.login()
	h.srv.Runner.Check = func(_ context.Context, _ string, cfg map[string]string, _ []byte) checks.Result {
		return checks.Result{Checked: time.Now(), Err: errors.New("connection refused")}
	}
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://docker-proxy:2375"})
	_, b, _ := h.post("/systems/"+itoa(id), dockerAdd(h.csrf("/systems"), "url", "https://192.0.2.9"))
	for _, want := range []string{"has no port", "http://192.0.2.9:2375", "It was http://docker-proxy:2375 before"} {
		if !strings.Contains(b, want) {
			t.Errorf("the failed test does not say %q", want)
		}
	}
}

// An address that takes the connection and never answers must not hold the page until the server gives up on it.
func TestAnAddressThatNeverAnswersDoesNotHoldThePage(t *testing.T) {
	was := findWait
	findWait = 200 * time.Millisecond
	defer func() { findWait = was }()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	h := newHarness(t)
	h.login()
	start := time.Now()
	c, _, _ := h.post("/systems/new", dockerAdd(h.csrf("/systems"), "url", "http://"+ln.Addr().String(), "preview", "1"))
	if ts, _ := h.st.Targets(); c != 200 || len(ts) != 1 || time.Since(start) > 5*time.Second {
		t.Fatalf("%d after %s, %d saved", c, time.Since(start), len(ts))
	}
}
