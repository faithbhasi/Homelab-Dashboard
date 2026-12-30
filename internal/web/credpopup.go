package web

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
	"github.com/faithbhasi/homelab-dashboard/internal/updater"
)

// The credentials popup: the read-only check credential and the update login of one system, side by side
// and never mixed. Neither is ever sent to the browser, only the name it is for and its age.

// forgotten follows the store after it erased what was saved for the machine a system pointed at before.
func (s *Server) forgotten(old *store.Target, what string) {
	if strings.Contains(what, "check") {
		s.Vault.Wipe("target:" + itoa(old.ID))
	}
	// before the first host key was pinned no login could be used, so what is held was typed for this one
	login := strings.Contains(what, "login") && old.Config["patch_host_key"] != ""
	js, _ := s.Store.JobsOf(old.ID)
	for _, j := range js {
		if login {
			s.Vault.Wipe(sched.JobKey(j.ID))
		}
		if login || j.Kind == jobs.KindGuest && strings.Contains(what, "check") { // a power token goes where the check goes
			s.Vault.Wipe(sched.VaultKey(j.ID))
		}
	}
	if strings.Contains(what, "login") && old.Mode().AtLeast(jobs.TrustArmed) {
		s.stepDown(old, old.Mode(), jobs.TrustManual)
		s.Store.SetMode(old.ID, jobs.TrustManual)
	}
	if old.Config["patch_host_key"] != "" || old.SecretSealed != "" {
		s.Store.Audit("system", "login-forgotten", old.Name+": its address or key changed, so what was saved for the old one is erased")
	}
}

// storedLogin opens the saved update login of a system. The caller zeroes it.
func (s *Server) storedLogin(tid int64) (patch.Cred, error) {
	key := sched.SSHCredKey(tid)
	sealed := s.Store.Cred(key)
	if sealed == "" {
		return patch.Cred{}, errors.New("no login is saved")
	}
	b, err := s.Box.Open(sealed, store.CredAAD(key))
	if err != nil {
		return patch.Cred{}, errors.New("the saved login could not be read. Save it again")
	}
	defer secrets.Zero(b)
	return sched.DecodeCred(b)
}

// saveLogin seals an update login for a system. Only a machine with a pinned host key can have one.
func (s *Server) saveLogin(actor string, t *store.Target, c patch.Cred) error {
	if sched.Endpoint(t) != nil {
		return errors.New("Confirm the address and host key of the machine first, so the login can only ever go there.")
	}
	blob, key := sched.EncodeCred(c), sched.SSHCredKey(t.ID)
	sealed := s.Box.Seal(blob, store.CredAAD(key))
	secrets.Zero(blob)
	if err := s.Store.SetCred(key, sealed); err != nil {
		return err
	}
	if !t.Mode().AtLeast(jobs.TrustArmed) {
		s.Store.SetMode(t.ID, jobs.TrustArmed) // a stored login is what Armed means; nobody has to pick it
	}
	s.Store.Audit(actor, "ssh-login-stored", t.Name+": user "+c.User+" (encrypted)")
	return nil
}

func (s *Server) forgetLogin(actor string, t *store.Target) {
	s.Store.SetCred(sched.SSHCredKey(t.ID), "")
	s.stepDown(t, t.Mode(), jobs.TrustManual)
	if t.Mode().AtLeast(jobs.TrustArmed) {
		s.Store.SetMode(t.ID, jobs.TrustManual)
	}
	s.Store.Audit(actor, "ssh-login-removed", t.Name)
}

// saveCheck replaces the check credential, but only with one that works.
func (s *Server) saveCheck(ctx context.Context, actor string, t *store.Target, secret string) error {
	sp := specs[t.Kind]
	if sp.SecretArea {
		secret = normalisePEM(secret)
	} else {
		secret = strings.TrimSpace(secret) // a pasted token often carries a trailing newline
	}
	if sp.SecretLabel == "" {
		return errors.New("This kind of system has no stored credential.")
	}
	if secret == "" {
		return errors.New(sp.SecretLabel + " is required.")
	}
	plain := []byte(secret)
	defer secrets.Zero(plain)
	if res := s.Runner.Check(ctx, t.Kind, t.Config, plain); res.Err != nil {
		return errors.New("The new credential did not work, so nothing was changed: " + res.Err.Error())
	}
	if err := s.Store.SetTargetSecret(t.ID, s.Box.Seal(plain, t.AAD())); err != nil {
		return err
	}
	s.Vault.Wipe("target:" + itoa(t.ID))
	s.Store.Audit(actor, "credential-rotated", t.Name)
	return nil
}

// lastUser is the user name typed last for a system, or "".
func (s *Server) lastUser(tid int64) string { return s.Store.Setting("ssh_user:"+itoa(tid), "") }

// rememberUser keeps a typed user name, so every form offers it next time, whether or not the sign-in works.
// Only the name: a password is never kept unless the person saves the login.
func (s *Server) rememberUser(tid int64, name string) {
	if name = strings.TrimSpace(name); patch.ValidUser(name) && name != s.lastUser(tid) {
		s.Store.SetSetting("ssh_user:"+itoa(tid), name)
	}
}

// guessLogin is the address and user name to offer when nothing better is known.
func (s *Server) guessLogin(t *store.Target) (addr, user string) {
	if t.Kind == "homeassistant" {
		return t.Config["url"], sched.HATokenUser
	}
	if addr = t.Config["patch_addr"]; addr == "" {
		addr = guessAddr(t)
	}
	for _, u := range []string{s.lastUser(t.ID), s.storedUser(t.ID), t.Config["patch_user"]} {
		if u != "" {
			return addr, u
		}
	}
	return addr, "lighthouse"
}

type credView struct {
	T                          *store.Target
	Spec                       Spec
	Of                         string // the container, VM or LXC this was opened for
	CheckName                  string
	CheckSaved                 bool
	CheckAt                    time.Time
	CanUpdate, Locked          bool
	Addr, User, Fpr, Scan      string
	Pinned, Helper, Token      bool
	Login                      string
	LoginAt                    time.Time
	OK, Error, CheckOK, CheckE string
	Lines                      []string
}

func (s *Server) credView(t *store.Target) *credView {
	v := &credView{T: t, Spec: specs[t.Kind], CheckSaved: t.SecretSealed != "", CheckAt: t.SecretChanged,
		CanUpdate: patchable[t.Kind], Locked: t.NotifyOnly(), Helper: helperOK(t), Token: t.Kind == "homeassistant", Login: s.storedUser(t.ID)}
	for _, k := range []string{"token_id", "user"} {
		if v.CheckName == "" {
			v.CheckName = t.Config[k]
		}
	}
	if v.CheckName == "" {
		v.CheckName = v.Spec.SecretLabel
	}
	v.Addr, v.User = s.guessLogin(t)
	if _, hk, err := sched.SSHEndpoint(t); err == nil {
		v.Pinned, v.Fpr = true, checksFingerprint(hk)
	}
	v.LoginAt = s.Store.CredKeys("ssh:")[sched.SSHCredKey(t.ID)]
	return v
}

func (s *Server) renderCredPopup(w http.ResponseWriter, r *http.Request, ses *Sess, v *credView, status int) {
	s.render(w, r, ses, "credpopup", status, map[string]any{"Title": "Credentials for " + v.T.Name, "V": v, "Flash": flashFrom(r)})
}

func (s *Server) credPopup(w http.ResponseWriter, r *http.Request, ses *Sess) {
	t := s.credTarget(w, r, ses)
	if t == nil {
		return
	}
	v := s.credView(t)
	id, _ := strconv.ParseInt(r.URL.Query().Get("item"), 10, 64)
	if it, err := s.Store.Item(id); err == nil && it.TargetID == t.ID {
		s.render(w, r, ses, "credpopup", 200, map[string]any{"Title": "Credentials for " + it.Name(), "V": &credView{T: t, Of: it.Name()}})
		return
	}
	s.renderCredPopup(w, r, ses, v, 200)
}

func (s *Server) credPopupPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	t := s.credTarget(w, r, ses)
	if t == nil {
		return
	}
	actor, action := s.actor(ses), r.FormValue("action")
	check := strings.HasPrefix(action, "check-")
	show := func(code int, msg string) {
		now, err := s.Store.Target(t.ID)
		if err != nil {
			now = t
		}
		v := s.credView(now)
		switch {
		case check && code == 200:
			v.CheckOK = msg
		case check:
			v.CheckE = msg
		case code == 200:
			v.OK = msg
		default:
			v.Error = msg
		}
		if u := strings.TrimSpace(r.FormValue("ssh_user")); u != "" && code != 200 {
			v.User = u
		}
		s.renderCredPopup(w, r, ses, v, code)
	}
	done := func(flash string) { redirect(w, r, "/systems/"+itoa(t.ID)+"/credentials"+flashParam(flash)) }

	var asks []string
	switch action {
	case "login-save", "login-same":
		asks = []string{askSaveLogin}
	case "setup": // it saves a login and runs a script as root
		asks = []string{askSaveLogin, askScript}
	}
	if t.Kind == "homeassistant" && (action == "setup" || action == "pin") {
		show(400, "Home Assistant is updated through its API, so there is nothing to set up on the machine.")
		return
	}
	if !check && (!patchable[t.Kind] || (t.NotifyOnly() && action != "login-forget")) {
		show(400, "Lighthouse does not update this system, so it takes no update login.")
		return
	}
	s.rememberUser(t.ID, r.FormValue("ssh_user"))
	var typed patch.Cred
	if action == "login-save" || action == "setup" || (action == "login-test" && r.FormValue("ssh_password")+r.FormValue("ssh_key") != "") {
		var err error
		if typed, err = sshCredFrom(r, ""); err != nil {
			show(400, err.Error())
			return
		}
		defer zeroCred(&typed)
		if sched.Endpoint(t) != nil {
			show(400, "Confirm the address and host key of the machine first, so the login can only ever go there.")
			return
		}
	}
	if code, msg := s.guard(r, ses, "credentials-"+action, asks...); code != 0 {
		show(code, msg)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()

	switch action {
	case "check-save":
		if err := s.saveCheck(ctx, actor, t, r.FormValue("secret")); err != nil {
			show(400, err.Error())
			return
		}
		done("rotated")
	case "check-test":
		plain, err := s.Box.Open(t.SecretSealed, t.AAD())
		if t.SecretSealed == "" {
			plain, err = nil, nil
		}
		if err != nil {
			show(400, "The saved credential cannot be read: "+err.Error()+". Was master.key replaced? Save it again.")
			return
		}
		res := s.Runner.Check(ctx, t.Kind, t.Config, plain)
		secrets.Zero(plain)
		s.Store.Audit(actor, "credential-tested", t.Name)
		if res.Err != nil {
			show(400, "Test failed: "+res.Err.Error())
			return
		}
		show(200, "Works.")
	case "check-forget":
		if err := s.Store.SetTargetSecret(t.ID, ""); err != nil {
			show(500, err.Error())
			return
		}
		s.Vault.Wipe("target:" + itoa(t.ID))
		s.Store.Audit(actor, "credential-forgotten", t.Name)
		done("deleted")
	case "pin":
		s.pinFromPopup(w, r, ses, t, show)
	case "login-save":
		if err := s.saveLogin(actor, t, typed); err != nil {
			show(400, err.Error())
			return
		}
		done("login-stored")
	case "login-same": // Home Assistant only: its check token installs updates too, because the owner said so
		if t.Kind != "homeassistant" || t.SecretSealed == "" {
			show(400, "There is no saved check token to use.")
			return
		}
		plain, err := s.Box.Open(t.SecretSealed, t.AAD())
		if err != nil {
			show(400, "The saved check token cannot be read. Save it again.")
			return
		}
		defer secrets.Zero(plain)
		if err := s.saveLogin(actor, t, patch.Cred{User: sched.HATokenUser, Password: plain}); err != nil {
			show(400, err.Error())
			return
		}
		done("login-stored")
	case "login-test":
		cred, err := typed, error(nil)
		if typed.User == "" {
			if cred, err = s.storedLogin(t.ID); err != nil {
				show(400, "Type the login to test, or save one first.")
				return
			}
			defer zeroCred(&cred)
		}
		v := s.credView(t)
		v.Lines = s.tryLogin(ctx, t, func() (patch.Cred, error) { return copyCred(cred), nil })
		s.Store.Audit(actor, "ssh-login-tested", t.Name+": user "+cred.User)
		s.renderCredPopup(w, r, ses, v, 200)
	case "login-forget":
		s.forgetLogin(actor, t)
		done("login-removed")
	case "setup":
		if err := s.setupHelper(ctx, actor, t, typed); err != nil {
			show(502, "The machine was not set up: "+sched.Plain(err))
			return
		}
		show(200, "Done. "+t.Name+" can now be updated with the saved login, only through the helper.")
	default:
		show(400, "Unknown action.")
	}
}

// pinFromPopup reads the host key of an address and pins it once its fingerprint is confirmed.
func (s *Server) pinFromPopup(w http.ResponseWriter, r *http.Request, ses *Sess, t *store.Target, show func(int, string)) {
	addr := strings.TrimSpace(r.FormValue("addr"))
	if addr == "" || strings.ContainsAny(addr, " \t/'\"") {
		show(400, "Enter the IP address or host name of the machine itself, for example 192.168.1.20.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	pk, err := checks.ScanHostKey(ctx, hostPort(addr))
	if err != nil {
		show(400, scanErr(addr, err))
		return
	}
	line, fpr := checks.HostKeyLine(pk)
	if r.FormValue("trust") != fpr {
		v := s.credView(t)
		v.Addr, v.Scan, v.Pinned = addr, fpr, false
		s.renderCredPopup(w, r, ses, v, 200)
		return
	}
	cfg := map[string]string{}
	for k, v := range t.Config {
		cfg[k] = v
	}
	cfg["patch_addr"], cfg["patch_host_key"] = addr, line
	delete(cfg, "ssh_cand_key")
	if err := s.Store.UpdateTarget(t.ID, t.Name, cfg); err != nil {
		show(500, err.Error())
		return
	}
	s.Store.Audit(s.actor(ses), "access-saved", t.Name+": "+addr+" host key pinned "+fpr)
	show(200, "Machine confirmed. Lighthouse will only connect to that address and that host key.")
}

// setupHelper puts the helper script and its sudoers rule on a machine with the login just typed, so that
// a saved login can update the operating system without being a root shell. That login is then saved,
// unless another one already is: then the rule is for the saved one and the typed one is not kept.
func (s *Server) setupHelper(ctx context.Context, actor string, t *store.Target, c patch.Cred) error {
	user := s.storedUser(t.ID)
	keep := user == ""
	if keep {
		user = c.User
	}
	addr, hk, err := sched.SSHEndpoint(t)
	if err != nil {
		return err
	}
	ex, err := s.Sched.Dial(ctx, addr, hk, copyCred(c))
	if err != nil {
		return err
	}
	defer ex.Close()
	if out, err := ex.Root(ctx, helperInstall(user)); err != nil {
		if out = strings.TrimSpace(out); out != "" {
			err = errors.New(out)
		}
		return err
	}
	cfg := map[string]string{}
	for k, v := range t.Config {
		cfg[k] = v
	}
	cfg["helper"] = "1"
	if err := s.Store.UpdateTarget(t.ID, t.Name, cfg); err != nil {
		return err
	}
	s.Store.Audit(actor, "helper-installed", t.Name+": "+updater.HelperPath+" for user "+user)
	if !keep {
		return nil
	}
	return s.saveLogin(actor, t, c)
}

// helperInstall is the script setupHelper runs as root. The files travel encoded inside it, because the
// sudo password already uses standard input. A sudoers file is checked before it goes live, and one that
// was there is kept next to it (sudo ignores names with a dot).
func helperInstall(user string) string {
	b64 := func(v string) string { return base64.StdEncoding.EncodeToString([]byte(v)) }
	sc := `set -e
umask 077
command -v systemd-run >/dev/null || { echo "this machine has no systemd, which the helper needs"; exit 1; }
command -v apt-get >/dev/null || { echo "this machine does not use apt, so the helper cannot update it"; exit 1; }
d=$(mktemp -d); trap 'rm -rf "$d"' EXIT
echo ` + b64(updater.HelperScript()) + ` | base64 -d > "$d/arm"
sh -n "$d/arm"
`
	if user != "root" { // root needs no rule
		sc += `echo ` + b64(updater.Sudoers(user)) + ` | base64 -d > "$d/rule"
visudo -c -f "$d/rule" >/dev/null
f=/etc/sudoers.d/lighthouse
if [ -e "$f" ] && ! cmp -s "$f" "$d/rule"; then cp -p "$f" "$f.before"; fi
install -o root -g root -m 0440 "$d/rule" "$f"
`
	}
	return sc + `install -o root -g root -m 0755 "$d/arm" ` + updater.HelperPath + "\n"
}

func copyCred(c patch.Cred) patch.Cred {
	b := func(x []byte) []byte { return append([]byte(nil), x...) }
	return patch.Cred{User: c.User, Password: b(c.Password), Key: b(c.Key), Passphrase: b(c.Passphrase)}
}
