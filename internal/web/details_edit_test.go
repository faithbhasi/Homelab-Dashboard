package web

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// The popup of a system shows what it knows and lets you change it in the same place: name, address with
// its port, both logins. No saved value is sent to the browser.
func TestTheDetailsPopupEditsTheSystem(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg("host_addr", "192.0.2.50"))
	id := itoa(e.id)
	e.saveLogin(t, "faith")
	pve, _ := e.h.st.CreateTarget("pve", "proxmox", map[string]string{"url": "https://192.0.2.10:8006", "node": "pve", "token_id": "mon@pve!check"})
	pt, _ := e.h.st.Target(pve)
	e.h.st.SetTargetSecret(pve, e.h.box.Seal([]byte("check-secret-value"), pt.AAD()))

	_, page, _ := e.h.get("/systems/" + id + "/details")
	for _, want := range []string{`action="/systems/` + id + `"`, `name="name" value="VM"`, `name="host_addr" value="192.0.2.50"`, `action="/systems/` + id + `/credentials"`,
		`name="ssh_user" value="faith"`, `name="addr" value="10.0.0.7"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the popup lacks %s", want)
		}
	}
	if strings.Contains(page, "hunter2-secret") {
		t.Error("a saved password reached the browser")
	}
	_, page, _ = e.h.get("/systems/" + itoa(pve) + "/details")
	if !strings.Contains(page, `name="url" value="https://192.0.2.10:8006"`) || !strings.Contains(page, `name="token_id" value="mon@pve!check"`) || strings.Contains(page, "check-secret-value") {
		t.Error("address, port and token name can be edited, and the token itself stays hidden")
	}
}

func TestTheDetailsPopupEditsAContainer(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg())
	e.h.srv.Runner.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		return checks.Result{Checked: time.Now(), FoundAll: true, Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}}, Found: []checks.Found{{Kind: "container", Key: "web", Name: "web"}}}
	}
	e.h.scan()
	its, _ := e.h.st.Items(e.id)
	web := its[slices.IndexFunc(its, func(i store.Item) bool { return i.Kind == "container" })]
	e.h.st.SetItemURL(web.ID, "http://192.0.2.50:8080")
	_, page, _ := e.h.get("/systems/" + itoa(e.id) + "/details?sel=" + url.QueryEscape(itoa(e.id)+":c:web"))
	if !strings.Contains(page, `action="/items/`+itoa(web.ID)+`"`) || !strings.Contains(page, `value="http://192.0.2.50:8080"`) {
		t.Fatalf("a container's name and address can be edited in its popup: %s", page)
	}
}
