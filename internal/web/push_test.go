package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/faithbhasi/homelab-dashboard/internal/hapush"
)

const pushSecret = "a shared secret of 25+ chars!!"

func TestPushSecondFactor(t *testing.T) {
	h := newHarness(t)
	var last struct{ Challenge string }
	ha := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&last)
		w.WriteHeader(200)
	}))
	defer ha.Close()
	svc, err := hapush.New(hapush.Config{WebhookURL: ha.URL + "/api/webhook/x", Secret: pushSecret})
	if err != nil {
		t.Fatal(err)
	}
	h.srv.Push = svc
	h.srv.Mount("POST /hook/ha-push", svc.Callback())

	approve := func(number string) {
		req, _ := http.NewRequest("POST", h.ts.URL+"/hook/ha-push", strings.NewReader(`{"challenge":"`+last.Challenge+`","number":"`+number+`"}`))
		req.Header.Set("X-Updmon-Secret", pushSecret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}

	sec, _ := h.setupAdmin()
	tok := h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.signIn(sec, 30)
	tok = h.csrf("/settings")

	// untested push cannot be chosen
	if code, _, _ := h.post("/settings", url.Values{"csrf": {tok}, "action": {"second"}, "second": {"push"}}); code != 400 {
		t.Fatalf("untested push selectable: %d", code)
	}
	// test prompt, approved with the right number
	if code, _, loc := h.post("/settings", url.Values{"csrf": {tok}, "action": {"pushtest"}}); code != 303 || loc != "/settings/pushtest" {
		t.Fatalf("pushtest: %d %q", code, loc)
	}
	_, body, _ := h.get("/settings/pushtest")
	if !strings.Contains(body, "bignum") {
		t.Fatal("test page should show the number")
	}
	approve(svc.Number(last.Challenge))
	if code, _, loc := h.get("/settings/pushtest"); code != 303 || !strings.HasPrefix(loc, "/settings") {
		t.Fatalf("approved test: %d %q", code, loc)
	}
	if code, _, _ := h.post("/settings", h.stepVals(sec, tok, 30, url.Values{"action": {"second"}, "second": {"push"}})); code != 303 {
		t.Fatalf("tested push not selectable: %d", code)
	}

	// sign in again using the phone
	h.post("/logout", url.Values{"csrf": {tok}})
	h.post("/login", url.Values{"username": {"admin"}, "password": {goodPW}})
	tok = h.csrf("/login/second")
	if code, _, loc := h.post("/login/push", url.Values{"csrf": {tok}}); code != 303 || loc != "/login/push" {
		t.Fatalf("start push: %d %q", code, loc)
	}
	_, body, _ = h.get("/login/push")
	if !strings.Contains(body, svc.Number(last.Challenge)) {
		t.Fatal("number not shown to the person signing in")
	}
	if code, _, _ := h.get("/"); code != 303 {
		t.Fatal("dashboard visible before approval")
	}
	// the wrong number denies and does not sign in
	approve("00")
	if code, _, _ := h.get("/login/push"); code != 401 {
		t.Fatalf("denied push: %d", code)
	}
	if code, _, loc := h.get("/"); code != 303 || loc != "/login" {
		t.Fatalf("signed in after a denial: %d %q", code, loc)
	}
	// try again, this time right
	h.post("/login", url.Values{"username": {"admin"}, "password": {goodPW}})
	tok = h.csrf("/login/second")
	h.post("/login/push", url.Values{"csrf": {tok}})
	approve(svc.Number(last.Challenge))
	if code, _, loc := h.get("/login/push"); code != 303 || loc != "/" {
		t.Fatalf("approved push: %d %q", code, loc)
	}
	if code, _, _ := h.get("/"); code != 200 {
		t.Fatalf("dashboard after approval: %d", code)
	}
}
