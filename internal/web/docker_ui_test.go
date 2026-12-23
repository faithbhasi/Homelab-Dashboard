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

const ctrID = "0123456789abcdef0123456789abcdef"

func TestDockerStartStop(t *testing.T) {
	h := newHarness(t)
	sec, _ := h.setupAdmin()
	tok := h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.signIn(sec, 30)
	u, _ := h.st.UserByName("admin")
	h.st.SetUserTOTPStep(u.ID, 0) // the sign-in spent a code; the test needs fresh ones

	var mu sync.Mutex
	var posts []string
	allow := true
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "POST" {
			if !allow {
				w.WriteHeader(403)
				return
			}
			posts = append(posts, r.URL.Path)
			w.WriteHeader(204)
			return
		}
		w.Write([]byte(`[{"Id":"` + ctrID + `","Names":["/web"],"Image":"nginx","ImageID":"sha256:x","State":"running","Status":"Up 2 hours"}]`))
	}))
	defer proxy.Close()

	// off by default: nothing is listed and nothing can be posted
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": proxy.URL})
	base := "/containers/" + itoa(id) + "/" + ctrID
	tok = h.csrf("/systems")
	code := func(extra url.Values, act string) (int, string) {
		v := url.Values{"csrf": {tok}, "password": {goodPW}, "code": {auth.TOTP(sec, time.Now().Unix(), 6)}}
		for k, x := range extra {
			v[k] = x
		}
		c, b, _ := h.post(base+"/"+act, v)
		return c, b
	}
	if c, _ := code(nil, "stop"); c != 403 {
		t.Fatalf("control must be off by default, got %d", c)
	}
	h.st.UpdateTarget(id, "VM", map[string]string{"url": proxy.URL, "control": "1"})

	if _, body, _ := h.get("/systems?type=container"); !strings.Contains(body, "web") || !strings.Contains(body, "Stop") {
		t.Fatal("container not listed")
	}
	// a request without the CSRF token is refused, nothing sent
	if c, _, _ := h.post(base+"/stop", url.Values{}); c != 403 {
		t.Fatalf("missing CSRF token: %d", c)
	}
	// bad action and bad id
	if c, _ := code(nil, "kill"); c != 400 {
		t.Fatalf("bad action: %d", c)
	}
	if len(posts) != 0 {
		t.Fatalf("something was sent without a valid credential: %v", posts)
	}
	// restart and stop need the password and a fresh code
	if c, _, _ := h.post(base+"/restart", url.Values{"csrf": {tok}}); c != 401 || len(posts) != 0 {
		t.Fatalf("restart without a password or code must be refused: %d %v", c, posts)
	}
	if c, _ := code(url.Values{"password": {"wrong"}}, "stop"); c != 401 || len(posts) != 0 {
		t.Fatalf("stop with a wrong password must be refused: %d %v", c, posts)
	}
	h.st.SetUserTOTPStep(u.ID, 0)
	// restart works the same way and is audited
	if c, _ := code(nil, "restart"); c != 303 {
		t.Fatalf("restart: %d", c)
	}
	if len(posts) != 1 || posts[0] != "/containers/"+ctrID+"/restart" {
		t.Fatalf("restart posts: %v", posts)
	}
	posts = nil
	// good credentials
	if c, _ := code(url.Values{"code": {auth.TOTP(sec, time.Now().Unix()+30, 6)}}, "stop"); c != 303 {
		t.Fatalf("stop: %d", c)
	}
	if len(posts) != 1 || posts[0] != "/containers/"+ctrID+"/stop" {
		t.Fatalf("posts: %v", posts)
	}
	// start needs no password and no code: the signed-in person is enough
	posts = nil
	if c, _, _ := h.post(base+"/start", url.Values{"csrf": {tok}}); c != 303 || len(posts) != 1 {
		t.Fatalf("start without a password or code: %d %v", c, posts)
	}
	// proxy still read-only: a clear message
	allow = false
	h.st.SetUserTOTPStep(u.ID, 0)
	if c, body := code(url.Values{"code": {auth.TOTP(sec, time.Now().Unix()+30, 6)}}, "start"); c != 502 || !strings.Contains(body, "POST=1") {
		t.Fatalf("read-only proxy: %d", c)
	}
	_, body, _ := h.get("/settings/audit")
	for _, w := range []string{"container-stop", "container-restart", "container-start-failed"} {
		if !strings.Contains(body, w) {
			t.Errorf("audit lacks %s", w)
		}
	}
}
