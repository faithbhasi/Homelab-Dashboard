package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/oidc"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// atOnce runs f n times at the same moment and counts the answers that were not 429.
func atOnce(n int, f func(i int) int) (checked int) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if c := f(i); c != http.StatusTooManyRequests {
				mu.Lock()
				checked++
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()
	return checked
}

func TestGuessesSentAtOnceStillCountOneByOne(t *testing.T) {
	const n, most = 40, 8 // 8 is the limit of one address
	post := func(c *http.Client, u string, f url.Values) int {
		resp, err := c.PostForm(u, f)
		if err != nil {
			return http.StatusTooManyRequests
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	t.Run("password", func(t *testing.T) {
		h := newHarness(t)
		h.setupAdmin()
		if got := atOnce(n, func(i int) int {
			return post(http.DefaultClient, h.ts.URL+"/login", url.Values{"username": {"admin"}, "password": {fmt.Sprint("wrong password ", i)}})
		}); got > most {
			t.Fatalf("%d passwords were tried, the limit is %d", got, most)
		}
	})
	t.Run("sign-in code", func(t *testing.T) {
		h := newHarness(t)
		h.setupAdmin()
		c, tok := h.pwClient()
		if got := atOnce(n, func(i int) int {
			return post(c, h.ts.URL+"/login/second", url.Values{"csrf": {tok}, "code": {fmt.Sprintf("%06d", i)}})
		}); got > most {
			t.Fatalf("%d codes were tried, the limit is %d", got, most)
		}
	})
	t.Run("confirming an action", func(t *testing.T) {
		h := newHarness(t)
		h.setupAdmin()
		u, _ := h.st.UserByName("admin")
		if got := atOnce(n, func(i int) int {
			r := httptest.NewRequest("POST", "/", strings.NewReader(url.Values{"password": {goodPW}, "code": {fmt.Sprintf("%06d", i)}}.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			code, _ := h.srv.stepUp(r, &Sess{User: u, S: &store.Session{}}, "test")
			return code
		}); got > most {
			t.Fatalf("%d codes were tried, the limit is %d", got, most)
		}
	})
}

func TestPowerTokenIsForgottenWhenItsServerChanges(t *testing.T) {
	base := map[string]string{"url": "https://10.0.0.5:8006", "node": "pve1", "token_id": "ro@pve!m", "control": "1", "tls_pin": "aa", "patch_addr": "10.0.0.5", "patch_host_key": "k"}
	for key, val := range map[string]string{"url": "https://10.0.0.66:8006", "tls_pin": "bb"} {
		h := newHarness(t)
		id, _ := h.st.CreateTarget("Rack", "proxmox", base)
		ids := map[string]int64{}
		for kind, action := range map[string]string{"guest": "reboot", "script": "run"} {
			tid, err := h.st.CreateTask(&store.Task{Name: kind, Kind: kind, TargetID: id, Action: action, Subject: "101", Node: "pve1", CType: "lxc", Label: kind, Enabled: true,
				When: jobs.When{Mode: jobs.ModeWindow, Days: 1, Start: "03:00"}})
			if err != nil {
				t.Fatal(err)
			}
			h.srv.Vault.Put(sched.VaultKey(tid), []byte("admin@pve!power\ntyped"), time.Hour)
			h.st.SetTaskCred(tid, "sealed")
			ids[kind] = tid
		}
		cfg := map[string]string{}
		for k, v := range base {
			cfg[k] = v
		}
		if h.st.UpdateTarget(id, "New name", cfg); !h.srv.Vault.Has(sched.VaultKey(ids["guest"])) || h.st.TaskCred(ids["guest"]) == "" {
			t.Fatal("a new name is no reason to forget the token")
		}
		cfg[key] = val
		if err := h.st.UpdateTarget(id, "Rack", cfg); err != nil {
			t.Fatal(err)
		}
		if h.srv.Vault.Has(sched.VaultKey(ids["guest"])) || h.st.TaskCred(ids["guest"]) != "" {
			t.Errorf("%s changed: the power token would go to the new server", key)
		}
		if gone := !h.srv.Vault.Has(sched.VaultKey(ids["script"])) && h.st.TaskCred(ids["script"]) == ""; gone != (key == "url") {
			t.Errorf("%s changed: login of the script forgotten = %v", key, gone)
		}
	}
}

func TestReauthLeavesThroughAPageNotTheForm(t *testing.T) {
	var idp *httptest.Server
	idp = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"issuer": idp.URL, "authorization_endpoint": idp.URL + "/auth", "token_endpoint": idp.URL + "/token", "jwks_uri": idp.URL + "/jwks"})
	}))
	defer idp.Close()
	h := newHarness(t)
	var err error
	if h.srv.OIDC, err = oidc.New(oidc.Config{Issuer: idp.URL, ClientID: "lh", RedirectURL: "https://dash/login/oidc/callback", Allowed: []string{"me"}}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.srv.reauthStart(w, httptest.NewRequest("POST", "/reauth", nil), &Sess{User: &store.User{Name: "oidc:me"}, S: &store.Session{Stage: "full", CSRF: "x"}})
	body := w.Body.String()
	// Chromium applies form-action 'self' to the redirects of a posted form too, so a 302 to the provider is blocked
	if w.Code != 200 || w.Header().Get("Location") != "" {
		t.Fatalf("answered %d to %q", w.Code, w.Header().Get("Location"))
	}
	if !strings.Contains(body, `http-equiv="refresh" content="1;url=`+idp.URL+"/auth?") || !strings.Contains(body, `href="`+idp.URL+"/auth?") {
		t.Fatalf("no way on to the provider:\n%s", body)
	}
}
