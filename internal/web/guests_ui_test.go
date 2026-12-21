package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
)

func TestProxmoxGuestPower(t *testing.T) {
	h := newHarness(t)
	sec, _ := h.setupAdmin()
	tok := h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.signIn(sec, 30)
	u, _ := h.st.UserByName("admin")
	h.st.SetUserTOTPStep(u.ID, 0)

	var mu sync.Mutex
	var posts []string
	var auths []string
	allow := true
	pve := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "POST" {
			auths = append(auths, r.Header.Get("Authorization"))
			if !allow {
				w.WriteHeader(403)
				return
			}
			posts = append(posts, r.URL.Path)
			w.Write([]byte(`{"data":"UPID:x"}`))
			return
		}
		w.Write([]byte(`{"data":[{"type":"qemu","name":"web","node":"pve1","vmid":100,"status":"running"},{"type":"lxc","name":"dns","node":"pve1","vmid":101,"status":"stopped"},{"type":"qemu","name":"tpl","node":"pve1","vmid":9000,"status":"stopped","template":1}]}`))
	}))
	defer pve.Close()

	cfg := map[string]string{"url": pve.URL, "node": "pve1", "token_id": "ro@pve!mon"}
	id, _ := h.st.CreateTarget("Rack", "proxmox", cfg)
	tg, _ := h.st.Target(id)
	h.st.SetTargetSecret(id, h.box.Seal([]byte("read only token secret value 123"), tg.AAD()))

	base := "/guests/" + itoa(id) + "/pve1/qemu/100"
	tok = h.csrf("/systems")
	send := func(extra url.Values, path string) (int, string) {
		v := url.Values{"csrf": {tok}, "password": {goodPW}, "code": {auth.TOTP(sec, time.Now().Unix(), 6)},
			"token_id": {"admin@pve!power"}, "token_secret": {"typed secret"}}
		for k, x := range extra {
			v[k] = x
		}
		h.st.SetUserTOTPStep(u.ID, 0)
		c, b, _ := h.post(path, v)
		return c, b
	}
	if c, _ := send(nil, base+"/reboot"); c != 403 {
		t.Fatalf("must be off by default, got %d", c)
	}
	cfg["control"] = "1"
	h.st.UpdateTarget(id, "Rack", cfg)

	_, body, _ := h.get("/systems")
	if !strings.Contains(body, "web") || !strings.Contains(body, "dns") || strings.Contains(body, "tpl") {
		t.Fatal("guest list wrong (templates must be hidden)")
	}
	if c, _, _ := h.post(base+"/reboot", url.Values{"token_id": {"x"}, "token_secret": {"y"}}); c != 403 {
		t.Fatalf("missing CSRF token: %d", c)
	}
	if c, _ := send(url.Values{"token_secret": {""}}, base+"/reboot"); c != 400 {
		t.Fatalf("missing token: %d", c)
	}
	if c, _ := send(nil, base+"/destroy"); c != 400 {
		t.Fatalf("bad action: %d", c)
	}
	if c, _ := send(nil, "/guests/"+itoa(id)+"/pve1/qemu/555/reboot"); c != 404 {
		t.Fatalf("unknown guest: %d", c)
	}
	if len(posts)+len(auths) != 0 {
		t.Fatalf("something was sent without valid input: %v", posts)
	}
	if c, _, _ := h.post(base+"/reboot", url.Values{"csrf": {tok}, "token_id": {"x"}, "token_secret": {"y"}}); c != 401 || len(posts) != 0 {
		t.Fatalf("reboot without a password and code must be refused: %d", c)
	}
	if c, _ := send(nil, base+"/reboot"); c != 303 {
		t.Fatalf("reboot: %d", c)
	}
	if len(posts) != 1 || posts[0] != "/api2/json/nodes/pve1/qemu/100/status/reboot" {
		t.Fatalf("posts: %v", posts)
	}
	// the typed token is used, not the stored read-only one
	if auths[0] != "PVEAPIToken=admin@pve!power=typed secret" {
		t.Fatalf("auth header: %q", auths[0])
	}
	allow = false
	if c, body := send(nil, "/guests/"+itoa(id)+"/pve1/lxc/101/start"); c != 502 || !strings.Contains(body, "VM.PowerMgmt") {
		t.Fatalf("refused token: %d", c)
	}
	_, body, _ = h.get("/settings/audit")
	for _, w := range []string{"guest-reboot", "guest-start-failed"} {
		if !strings.Contains(body, w) {
			t.Errorf("audit lacks %s", w)
		}
	}
	if strings.Contains(body, "typed secret") {
		t.Error("typed token secret leaked into the audit log")
	}
}
