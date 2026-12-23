package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// A script runs as root (the SSH user itself, or through sudo) on a system that is already set up for
// patching, because that is where Lighthouse has a pinned SSH host key and an address. The SSH login is
// typed by the person, never the monitoring key.

// ScriptTimeout bounds one run.
const ScriptTimeout = 10 * time.Minute

type credBlob struct {
	U       string
	P, K, F []byte
}

// EncodeCred serialises an SSH login for the vault or for sealing.
func EncodeCred(c patch.Cred) []byte {
	b, _ := json.Marshal(credBlob{c.User, c.Password, c.Key, c.Passphrase})
	return b
}

// DecodeCred reads a login serialised by EncodeCred.
func DecodeCred(b []byte) (patch.Cred, error) { return decodeCred(b) }

func decodeCred(b []byte) (patch.Cred, error) {
	var x credBlob
	if err := json.Unmarshal(b, &x); err != nil {
		return patch.Cred{}, err
	}
	return patch.Cred{User: x.U, Password: x.P, Key: x.K, Passphrase: x.F}, nil
}

// ScriptEndpoint is the pinned address and host key of a system that scripts may run on.
func ScriptEndpoint(tg *store.Target) (addr string, hk ssh.PublicKey, err error) {
	if !tg.PatchEnabled {
		return "", nil, fmt.Errorf("%s is not switched on for patching, so Lighthouse has no pinned SSH host key for it", tg.Name)
	}
	a, key := strings.TrimSpace(tg.Config["patch_addr"]), tg.Config["patch_host_key"]
	if a == "" || key == "" {
		return "", nil, fmt.Errorf("%s has no saved SSH address and host key yet. Arm one patch job for it first (Patching page)", tg.Name)
	}
	hk, _, _, _, err = ssh.ParseAuthorizedKey([]byte(key))
	if err != nil {
		return "", nil, fmt.Errorf("the saved SSH host key for %s is not valid", tg.Name)
	}
	if _, _, e := net.SplitHostPort(a); e != nil {
		a = net.JoinHostPort(strings.Trim(a, "[]"), "22")
	}
	return a, hk, nil
}

// RunScript runs a script on a system with a login typed for it, and records the output on run id.
// It zeroes the credential. It never panics and always finishes the run record.
func (s *Scheduler) RunScript(ctx context.Context, runID int64, tg *store.Target, sc *store.Script, cred patch.Cred) (string, error) {
	defer func() {
		secrets.Zero(cred.Password)
		secrets.Zero(cred.Key)
		secrets.Zero(cred.Passphrase)
	}()
	out, err := s.runScript(ctx, tg, sc, cred)
	s.Store.FinishScriptRun(runID, err == nil, out+errTail(err))
	return out, err
}

func errTail(err error) string {
	if err == nil {
		return ""
	}
	return "\n[" + err.Error() + "]"
}

func (s *Scheduler) runScript(ctx context.Context, tg *store.Target, sc *store.Script, cred patch.Cred) (string, error) {
	addr, hk, err := ScriptEndpoint(tg)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, ScriptTimeout)
	defer cancel()
	ex, err := s.Dial(ctx, addr, hk, cred)
	if err != nil {
		return "", fmt.Errorf("could not sign in: %w", err)
	}
	defer ex.Close()
	return ex.Root(ctx, sc.Body)
}

// script runs a saved script as a job: with the login typed for it, the one saved with its schedule, or the
// update login saved for the system.
func (s *Scheduler) script(ctx context.Context, t *jobs.Job, tg *store.Target, l *jobs.Log) (string, error) {
	if tg.Kind == "docker" {
		return "", fmt.Errorf("scripts run on systems set up for patching")
	}
	id := int64(0)
	fmt.Sscanf(t.Subject, "%d", &id)
	sc, err := s.Store.Script(id)
	if err != nil {
		return "", fmt.Errorf("the script is gone")
	}
	var cred patch.Cred
	have := false
	err = s.Vault.With(VaultKey(t.ID), func(b []byte) error {
		c, e := decodeCred(b)
		cred, have = c, e == nil
		return e
	})
	if !have {
		if sealed := s.Store.TaskCred(t.ID); sealed != "" {
			if b, e := s.Box.Open(sealed, store.TaskCredAAD(t.ID)); e == nil {
				cred, e = decodeCred(b)
				have = e == nil
				secrets.Zero(b)
			}
		}
	}
	if !have {
		if cred, err = s.Login(t, tg); err != nil {
			return "", errors.New("the SSH login for this script has expired or Lighthouse restarted. Type it again under Automation, Armed & schedules, or save one for the system")
		}
	}
	by := "schedule:" + t.Name
	if t.When.Mode == jobs.ModeNow {
		by = t.Actor
	}
	runID, err := s.Store.BeginScriptRun(sc.ID, tg.ID, tg.Name, by)
	if err != nil {
		return "", err
	}
	l.Printf("Running %s on %s as %s.", sc.Name, tg.Name, cred.User)
	out, err := s.RunScript(ctx, runID, tg, sc, cred)
	l.Output(out)
	if err != nil {
		return "", err
	}
	return "done", nil
}
