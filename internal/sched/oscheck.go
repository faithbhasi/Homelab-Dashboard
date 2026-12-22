package sched

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// ErrNoStoredLogin means the system has no stored SSH login, so its packages cannot be read without a person.
var ErrNoStoredLogin = errors.New("no stored SSH login")

// OSPending is what a read of a machine's packages found.
type OSPending struct {
	Items  []string // "package old -> new"
	Reboot bool     // a reboot is waiting
}

// CheckOS reads the pending packages of a system over SSH with its stored login. It only runs read-only
// commands as the login's own user, never through sudo, and it needs the stored login: a login typed
// for a job is not used for scans.
func (s *Scheduler) CheckOS(ctx context.Context, tg *store.Target) (*OSPending, error) {
	sealed := s.Store.Cred(SSHCredKey(tg.ID))
	if sealed == "" {
		return nil, ErrNoStoredLogin
	}
	addr, hk, err := SSHEndpoint(tg)
	if err != nil {
		return nil, err
	}
	b, err := s.Box.Open(sealed, store.CredAAD(SSHCredKey(tg.ID)))
	if err != nil {
		return nil, errors.New("the stored SSH login could not be read. Store it again")
	}
	cred, err := decodeCred(b)
	secrets.Zero(b)
	if err != nil {
		return nil, errors.New("the stored SSH login could not be read. Store it again")
	}
	defer func() {
		secrets.Zero(cred.Password)
		secrets.Zero(cred.Key)
		secrets.Zero(cred.Passphrase)
	}()
	dctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	ex, err := s.Dial(dctx, addr, hk, cred)
	if err != nil {
		return nil, fmt.Errorf("could not sign in to %s: %s", addr, Plain(err))
	}
	defer ex.Close()
	out, err := patch.Run(dctx, ex, false, "env", "LC_ALL=C", "apt", "list", "--upgradable")
	if err != nil {
		return nil, fmt.Errorf("apt list failed: %w", err)
	}
	p := &OSPending{Items: checks.ParseAptList(out)}
	if _, err := patch.Run(dctx, ex, false, "test", "-f", "/var/run/reboot-required"); err == nil {
		p.Reboot = true
	}
	return p, nil
}
