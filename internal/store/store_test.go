package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

func open(t *testing.T) *Store {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestTargetsAndResults(t *testing.T) {
	s := open(t)
	id, err := s.CreateTarget("homelab", "proxmox", map[string]string{"url": "https://x:8006"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateTarget("homelab", "proxmox", nil); err == nil {
		t.Fatal("duplicate names must fail")
	}
	s.SetTargetSecret(id, "sealed")
	got, _ := s.Target(id)
	if got.Config["url"] != "https://x:8006" || got.SecretSealed != "sealed" || got.PatchEnabled {
		t.Fatalf("%+v", got)
	}
	s.SetPatchEnabled(id, true)
	r := checks.Result{Pending: []string{"a 1 -> 2"}, Resources: []checks.Resource{{Name: "vm1", Status: "running"}}, Checked: time.Now(), Err: errors.New("boom")}
	s.SaveResult(id, r)
	res, _ := s.Results()
	if rr := res[id]; rr.OK || rr.Err != "boom" || len(rr.Pending) != 1 || rr.Resources[0].Name != "vm1" {
		t.Fatalf("%+v", rr)
	}
	s.DeleteTarget(id)
	if res, _ := s.Results(); len(res) != 0 {
		t.Fatal("results must go with the target")
	}
}

func TestNewItemsOnlyAlertsOnce(t *testing.T) {
	s := open(t)
	f, _ := s.NewItems(1, []string{"a", "b"}, true)
	if len(f) != 2 {
		t.Fatal(f)
	}
	f, _ = s.NewItems(1, []string{"a", "b", "c"}, true)
	if len(f) != 1 || f[0] != "c" {
		t.Fatal("only c is new:", f)
	}
	f, _ = s.NewItems(1, []string{"c"}, true) // a, b were installed
	if len(f) != 0 {
		t.Fatal(f)
	}
	f, _ = s.NewItems(1, []string{"a", "c"}, true) // a is back
	if len(f) != 1 || f[0] != "a" {
		t.Fatal("reappearing item must alert again:", f)
	}
}

func TestSessionsExpire(t *testing.T) {
	s := open(t)
	s.CreateSession(Session{ID: "x", UserID: 1, Stage: "pw", CSRF: "c", Expires: time.Now().Add(-time.Second)})
	if _, err := s.Session("x"); err == nil {
		t.Fatal("expired session must not load")
	}
	s.CreateSession(Session{ID: "y", UserID: 1, Stage: "pw", CSRF: "c", Expires: time.Now().Add(time.Hour)})
	s.PromoteSession("y", "z", time.Now().Add(time.Hour))
	if ss, err := s.Session("z"); err != nil || ss.Stage != "full" {
		t.Fatal(err, ss)
	}
	if _, err := s.Session("y"); err == nil {
		t.Fatal("old id must be gone after promotion (session fixation)")
	}
}

func TestUserRoundTrip(t *testing.T) {
	s := open(t)
	u := &User{Name: "admin", Salt: []byte("salt"), Hash: []byte("hash"), MemKiB: 19456, Iters: 2}
	if err := s.CreateUser(u); err != nil {
		t.Fatal(err)
	}
	s.SetUserTOTP(u.ID, "sealed", true, []string{"h1", "h2"})
	got, _ := s.UserByName("admin")
	if !got.TOTPConfirmed || len(got.BackupHashes) != 2 || s.CountUsers() != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestNewItemsPartialResultKeepsWhatWasSeen(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.NewItems(1, []string{"a", "b"}, true)
	s.NewItems(1, []string{"a"}, false) // b missing only because part of the check failed
	if f, _ := s.NewItems(1, []string{"a", "b"}, true); len(f) != 0 {
		t.Fatalf("b was announced again after a partial scan: %v", f)
	}
}

func TestEverOK(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.AddHistory("2026-12-01", 1, checks.Result{Err: errors.New("down")})
	if s.EverOK(1) {
		t.Fatal("a failed check is not a baseline")
	}
	s.AddHistory("2026-12-02", 1, checks.Result{})
	if !s.EverOK(1) {
		t.Fatal("a successful check is")
	}
}
