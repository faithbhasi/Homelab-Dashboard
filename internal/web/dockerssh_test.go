package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/faithbhasi/homelab-dashboard/internal/patch"
)

// With a read-only Docker proxy, start and stop go over SSH to the confirmed machine: with the login typed in
// the popup, or the saved one. Only that one docker command is run, for the container that was just listed.
func TestStartAndStopOverSSHWhenTheProxyIsReadOnly(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"control": "1"})
	h := e.h
	h.askFor() // no step-up, that is tested in TestDockerStartStop
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			w.WriteHeader(403)
			return
		}
		w.Write([]byte(`[{"Id":"` + ctrID + `","Names":["/web"],"Image":"nginx","State":"exited"}]`))
	}))
	defer proxy.Close()
	cfg := map[string]string{"url": proxy.URL, "control": "1"}
	h.st.UpdateTarget(e.id, "VM", cfg)
	base := "/containers/" + itoa(e.id) + "/" + ctrID
	ran := func() string {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.cmds = slices.DeleteFunc(e.cmds, func(c string) bool { return strings.Contains(c, "reboot-required") || strings.Contains(c, "/proc/uptime") }) // the re-check after an action
		out := strings.Join(e.cmds, "\n")
		e.cmds = nil
		return out
	}

	// nothing confirmed yet: both the popup and the action say what to do, and nothing is dialled
	if _, body, _ := h.get(base + "/start?n=web"); !strings.Contains(body, "/systems/"+itoa(e.id)+"/credentials") || strings.Contains(body, `name="ssh_password"`) {
		t.Error("the popup must lead to the update login when the machine is not confirmed")
	}
	if c, body, _ := h.post(base+"/start", url.Values{"csrf": {e.tok}, "ssh_user": {"guest"}, "ssh_password": {"pw"}}); c != 502 || !strings.Contains(body, "Credentials") || ran() != "" {
		t.Errorf("unconfirmed machine: %d", c)
	}

	cfg["patch_addr"], cfg["patch_host_key"] = "10.0.0.7", updHostKey
	h.st.UpdateTarget(e.id, "VM", cfg)
	if _, body, _ := h.get(base + "/start?n=web"); !strings.Contains(body, `name="ssh_password"`) || !strings.Contains(body, "10.0.0.7") {
		t.Error("the popup must ask for the SSH login")
	}
	if c, _, _ := h.post(base+"/start", url.Values{"csrf": {e.tok}}); c != 502 || ran() != "" {
		t.Errorf("without a login: %d", c)
	}
	if c, _, _ := h.post(base+"/start", url.Values{"csrf": {e.tok}, "ssh_user": {"guest"}, "ssh_password": {"pw"}}); c != 303 {
		t.Errorf("typed login: %d", c)
	}
	if got := ran(); got != "'docker' 'start' '"+ctrID+"'" {
		t.Errorf("ran %q", got)
	}
	if h.srv.lastUser(e.id) != "guest" || h.st.Cred("ssh:"+itoa(e.id)) != "" {
		t.Error("the name is remembered, the password is not")
	}

	tg, _ := h.st.Target(e.id)
	if err := h.srv.saveLogin("admin", tg, patch.Cred{User: "guest", Password: []byte("pw")}); err != nil {
		t.Fatal(err)
	}
	if _, body, _ := h.get(base + "/stop?n=web"); strings.Contains(body, `name="ssh_password"`) || !strings.Contains(body, "saved update login") {
		t.Error("a saved login must not be asked again, and the popup says that it is used")
	}
	if c, _, _ := h.post(base+"/stop", url.Values{"csrf": {e.tok}}); c != 303 || ran() != "'docker' 'stop' '"+ctrID+"'" {
		t.Errorf("saved login: %d", c)
	}
	if log := h.auditLog(); !strings.Contains(log, "over SSH") {
		t.Error("the audit log must say that it went over SSH")
	}
}
