package sched

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// SnapshotCredKey is where the optional Proxmox snapshot token of a Proxmox system is kept, sealed.
func SnapshotCredKey(proxmoxID int64) string { return "pve-snap:" + strconv.FormatInt(proxmoxID, 10) }

// GuestRef is a Proxmox guest a Linux or Docker system runs in.
type GuestRef struct {
	Proxmox *store.Target
	Node    string
	Type    string
	VMID    int
}

// GuestOf reads the "pve_guest" link (proxmox id:node:type:vmid) of a system, or nil.
func (s *Scheduler) GuestOf(tg *store.Target) *GuestRef {
	v := tg.Config["pve_guest"]
	if v == "" {
		return nil
	}
	p := strings.Split(v, ":")
	if len(p) != 4 {
		return nil
	}
	id, err1 := strconv.ParseInt(p[0], 10, 64)
	vmid, err2 := strconv.Atoi(p[3])
	if err1 != nil || err2 != nil {
		return nil
	}
	px, err := s.Store.Target(id)
	if err != nil || px.Kind != "proxmox" {
		return nil
	}
	return &GuestRef{Proxmox: px, Node: p[1], Type: p[2], VMID: vmid}
}

// guestGuards runs the Proxmox guardrails before an update: a recent backup, and an optional snapshot.
// A guard that was asked for and cannot be checked stops the update: it never passes silently.
func (s *Scheduler) guestGuards(ctx context.Context, j *jobs.Job, tg *store.Target, l *jobs.Log) error {
	if j.Guard.BackupHours <= 0 && !j.Guard.Snapshot {
		return nil
	}
	g := s.GuestOf(tg)
	if g == nil {
		return errors.New("a backup check or snapshot was asked for, but " + tg.Name + " is not linked to a Proxmox guest. Link it in its update settings or switch the guard off")
	}
	cl := s.PVEClient(g.Proxmox.Config)
	if j.Guard.BackupHours > 0 {
		sec, err := s.Box.Open(g.Proxmox.SecretSealed, g.Proxmox.AAD())
		if err != nil {
			return fmt.Errorf("the Proxmox read-only token could not be opened: %w", err)
		}
		at, err := checks.ProxmoxLastBackup(ctx, cl, g.Proxmox.Config["url"], g.Node, g.VMID, g.Proxmox.Config["token_id"], string(sec))
		secrets.Zero(sec)
		if err != nil {
			return fmt.Errorf("backup check: %w", err)
		}
		age := s.now().Sub(at)
		if at.IsZero() || age > time.Duration(j.Guard.BackupHours)*time.Hour {
			if at.IsZero() {
				return fmt.Errorf("no successful Proxmox backup of guest %d was found, and %d hours were required", g.VMID, j.Guard.BackupHours)
			}
			return fmt.Errorf("the last successful backup of guest %d ended %s ago, older than the %d hours required", g.VMID, age.Round(time.Minute), j.Guard.BackupHours)
		}
		l.Printf("Backup check passed: guest %d was backed up %s ago.", g.VMID, age.Round(time.Minute))
	}
	if j.Guard.Snapshot {
		sealed := s.Store.Cred(SnapshotCredKey(g.Proxmox.ID))
		if sealed == "" {
			return errors.New("a snapshot was asked for, but no snapshot token is stored for " + g.Proxmox.Name + ". Store one in the update settings of this system")
		}
		b, err := s.Box.Open(sealed, store.CredAAD(SnapshotCredKey(g.Proxmox.ID)))
		if err != nil {
			return fmt.Errorf("the snapshot token could not be opened: %w", err)
		}
		id, sec, _ := strings.Cut(string(b), "\x00")
		secrets.Zero(b)
		name := "lighthouse_" + s.now().UTC().Format("20060102_1504")
		if err := checks.ProxmoxSnapshot(ctx, cl, g.Proxmox.Config["url"], g.Node, g.Type, g.VMID, name, id, sec); err != nil {
			return fmt.Errorf("snapshot: %w", err)
		}
		j.Set("snapshot", name)
		l.Printf("Snapshot %s of guest %d taken. Roll back to it in Proxmox if the update goes wrong.", name, g.VMID)
	}
	return nil
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}
