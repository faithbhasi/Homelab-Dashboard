package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestTheDialogOffersToSwitchOnUpdatingLighthouse(t *testing.T) {
	e := newWhenEnv(t, "manual", flowCfg)
	ct := updCompose("Up 2 hours", "sha256:"+strings.Repeat("a", 64))
	ct["Names"] = []string{"/lighthouse"}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { dockerAnswer(w, r, []map[string]any{ct}) }))
	defer proxy.Close()
	tg, _ := e.h.st.Target(e.id)
	tg.Config["url"] = proxy.URL
	e.h.st.UpdateTarget(e.id, tg.Name, tg.Config)
	start := "/updates/start?sel=" + itoa(e.id) + ":c:lighthouse"
	_, b, _ := e.h.get(start)
	if strings.Contains(b, "update manually") || strings.Contains(b, "systemd-run") {
		t.Error("it must be off at first, and not say that it cannot be done")
	}
	has(t, b, "updating Lighthouse from here is off", "Allow Lighthouse to update it")
	_, b, _ = e.h.get("/systems/" + itoa(e.id) + "/updates")
	has(t, b, "This is Lighthouse itself")
	if c, _, _ := e.h.post("/systems/"+itoa(e.id)+"/policy", url.Values{"csrf": {e.tok}, "item": {"c:lighthouse"}, "allow_set": {"1"}, "allow": {"1"}, "confirm": {"1"}}); c != 303 {
		t.Fatalf("switch on: %d", c)
	}
	_, _, loc := e.h.get(start)
	_, b, _ = e.h.get(loc)
	has(t, b, "systemd-run --quiet --wait --collect --unit=lighthouse-self docker compose", "up -d web")
}
