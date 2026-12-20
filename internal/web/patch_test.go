package web

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
)

type recExec struct {
	cmds *[]string
}

func (r recExec) Root(_ context.Context, cmd string) (string, error) {
	*r.cmds = append(*r.cmds, cmd)
	switch {
	case strings.Contains(cmd, "command -v systemd-run"):
		return "ok\n", nil
	case strings.Contains(cmd, "[ -d '/opt/stacks/updmon' ]"):
		return "yes\n", nil
	case strings.Contains(cmd, "list-timers"):
		return "Sun 01:00 29min - - updmon-0123abcd.timer updmon-0123abcd.service", nil
	}
	return "", nil
}
func (recExec) Close() error { return nil }

func mustRuns(t *testing.T, h *harness) []*jobs.Job {
	runs, err := h.st.JobsByKind(jobs.KindOS)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func TestPatchFlow(t *testing.T) {
	h := newHarness(t)
	sec, _ := h.setupAdmin()
	tok := h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.signIn(sec, 30)

	var cmds []string
	var dialed patch.Cred
	h.srv.Patch.Dial = func(ctx context.Context, addr string, hk ssh.PublicKey, c patch.Cred) (patch.Executor, error) {
		dialed = patch.Cred{User: c.User, Password: append([]byte{}, c.Password...)}
		return recExec{&cmds}, nil
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	spk, _ := ssh.NewPublicKey(pub)
	hostKey, _ := func() (string, string) { return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(spk))), "" }()

	id, err := h.st.CreateTarget("Docker VM", "linux", map[string]string{"addr": "10.0.3.40", "user": "updmon", "host_key": hostKey})
	if err != nil {
		t.Fatal(err)
	}
	path := "/patch/" + itoa(id)
	tok = h.csrf("/patch")

	// off by default: cannot even open the job form
	if code, _, _ := h.get(path); code != 403 {
		t.Fatalf("patching must be off by default, got %d", code)
	}
	h.post(path+"/enable", url.Values{"csrf": {tok}, "on": {"1"}})
	if code, _, _ := h.get(path); code != 200 {
		t.Fatalf("job form: %d", code)
	}

	form := func(extra url.Values) url.Values {
		v := url.Values{"csrf": {tok}, "addr": {"10.0.3.40"}, "host_key": {hostKey}, "user": {"root"}, "delay": {"30"}, "reboot": {"if-needed"},
			"compose": {"/opt/stacks/updmon"}, "gap": {"30"}, "job_id": {"0123abcd"}}
		for k, x := range extra {
			v[k] = x
		}
		return v
	}
	longPW := "a long admin password with spaces 42"

	// a short password is fine here: it is only held in memory for this job
	if code, body, _ := h.post(path, form(url.Values{"action": {"preview"}, "password": {"short"}})); code != 200 || strings.Contains(body, "at least 25") {
		t.Fatalf("short admin password should be accepted: %d", code)
	}
	if dialed.User == "" {
		t.Fatal("short password should have been used to connect")
	}
	h.post(path, form(url.Values{"action": {"forget"}}))
	dialed = patch.Cred{}
	// hostile values refused
	if code, _, _ := h.post(path, form(url.Values{"action": {"preview"}, "password": {longPW}, "compose": {"/x'; reboot; '"}})); code != 400 {
		t.Fatalf("shell metacharacters in compose folder accepted: %d", code)
	}
	if code, _, _ := h.post(path, form(url.Values{"action": {"preview"}, "password": {longPW}, "user": {"root; id"}})); code != 400 {
		t.Fatalf("bad user accepted: %d", code)
	}

	// arming without a held credential fails
	if code, _, _ := h.post(path, form(url.Values{"action": {"arm"}})); code == 303 {
		t.Fatal("armed without a credential")
	}
	if len(mustRuns(t, h)) != 0 {
		t.Fatal("a run was recorded for a failed arm")
	}

	// preview: connects, shows the exact script, arms nothing
	code, body, _ := h.post(path, form(url.Values{"action": {"preview"}, "password": {longPW}}))
	if code != 200 || !strings.Contains(body, "apt-get update") || !strings.Contains(body, "docker compose up -d") {
		t.Fatalf("preview: %d %s", code, regexpFind(body))
	}
	if strings.Contains(body, longPW) {
		t.Fatal("the password was echoed back into the page")
	}
	for _, c := range cmds {
		if strings.Contains(c, "systemd-run --quiet") {
			t.Fatal("preview must not arm anything")
		}
	}
	vk := h.srv.vaultKey(&Sess{S: h.sessionOf(t)}, id)
	if !h.srv.Vault.Has(vk) {
		t.Fatal("credential should be held in memory between preview and arm")
	}

	// arm: runs the arm command, wipes the credential, records a handed-off run
	u, _ := h.st.UserByName("admin")
	h.st.SetUserTOTPStep(u.ID, 0)
	if code, _, _ := h.post(path, form(url.Values{"action": {"arm"}})); code != 401 || len(mustRuns(t, h)) != 0 {
		t.Fatalf("arming without the Lighthouse password and a code must be refused: %d", code)
	}
	if code, _, _ := h.post(path, form(url.Values{"action": {"arm"}, "lh_password": {"wrong wrong wrong wrong"}, "lh_code": {auth.TOTP(sec, time.Now().Unix(), 6)}})); code != 401 {
		t.Fatalf("wrong Lighthouse password: %d", code)
	}
	if !h.srv.Vault.Has(vk) {
		t.Fatal("a refused arm must keep the held credential so the person can retry")
	}
	h.st.SetUserTOTPStep(u.ID, 0)
	code, _, loc := h.post(path, form(url.Values{"action": {"arm"}, "lh_password": {goodPW}, "lh_code": {auth.TOTP(sec, time.Now().Unix(), 6)}}))
	if code != 303 || !strings.HasPrefix(loc, "/") {
		t.Fatalf("arm: %d %q", code, loc)
	}
	armed := false
	for _, c := range cmds {
		if strings.Contains(c, "systemd-run --quiet --unit=updmon-0123abcd --on-active=1800s") {
			armed = true
		}
	}
	if !armed {
		t.Fatalf("arm command not issued: %q", cmds)
	}
	if h.srv.Vault.Has(vk) {
		t.Fatal("credential must be wiped after arming")
	}
	runs := mustRuns(t, h)
	if len(runs) != 1 || runs[0].State != jobs.Armed || runs[0].P("job_id") != "0123abcd" || runs[0].Kind != jobs.KindOS {
		t.Fatalf("runs: %+v", runs)
	}
	// the password is not in the database anywhere
	lines, _ := h.st.JobLog(runs[0].ID, 0)
	all := runs[0].Label + runs[0].LastMsg
	for k, v := range runs[0].Params {
		all += k + v
	}
	for _, l := range lines {
		all += l.Line
	}
	if strings.Contains(all, longPW) {
		t.Fatal("password leaked into the job record")
	}
	// reconcile closes it only after its time has passed
	h.srv.Patch.Reconcile()
	if r := mustRuns(t, h)[0]; r.State != jobs.Armed {
		t.Fatalf("closed too early: %s", r.State)
	}
	_ = time.Now
	if _, body, _ := h.get("/audit"); !strings.Contains(body, "patch-armed") {
		t.Fatal("arming not in the audit log")
	}
}

func regexpFind(body string) string {
	i := strings.Index(body, `role="alert"`)
	if i < 0 {
		return "(no alert)"
	}
	j := strings.Index(body[i:], "</p>")
	return body[i : i+j]
}

func TestPatchPreviewScansWhenNoKeyAndExplainsContainerNames(t *testing.T) {
	h := newHarness(t)
	sec, _ := h.setupAdmin()
	tok := h.csrf("/")
	h.post("/logout", url.Values{"csrf": {tok}})
	h.signIn(sec, 30)
	dialed := false
	h.srv.Patch.Dial = func(ctx context.Context, addr string, hk ssh.PublicKey, c patch.Cred) (patch.Executor, error) {
		dialed = true
		return nil, nil
	}
	id, _ := h.st.CreateTarget("Docker-VM", "docker", map[string]string{"url": "http://docker-proxy:2375"})
	path := "/patch/" + itoa(id)
	tok = h.csrf("/patch")
	h.post(path+"/enable", url.Values{"csrf": {tok}, "on": {"1"}})
	_, body, _ := h.get(path)
	if strings.Contains(body, `value="docker-proxy"`) {
		t.Fatal("a Docker socket proxy name must not be prefilled as the SSH address")
	}
	v := url.Values{"csrf": {tok}, "action": {"preview"}, "addr": {"docker-proxy"}, "user": {"root"}, "delay": {"30"},
		"reboot": {"never"}, "gap": {"30"}, "job_id": {"0123abcd"}, "password": {"a long admin password with spaces 42"}}
	code, body, _ := h.post(path, v)
	if code != 400 || !strings.Contains(body, "container name") || strings.Contains(body, "Scan the host key first") {
		t.Fatalf("expected a clear scan error, got %d", code)
	}
	if dialed {
		t.Fatal("must not dial with the credential before the host key is confirmed")
	}
}
