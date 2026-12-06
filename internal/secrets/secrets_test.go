package secrets

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBoxRoundTripAndBinding(t *testing.T) {
	dir := t.TempDir()
	b, created, err := OpenBox(dir)
	if err != nil || !created {
		t.Fatal(err, created)
	}
	if st, _ := os.Stat(filepath.Join(dir, "master.key")); st.Mode().Perm() != 0o600 {
		t.Fatalf("master key mode %v", st.Mode().Perm())
	}
	s := b.Seal([]byte("token-secret"), "target:1")
	if got, err := b.Open(s, "target:1"); err != nil || string(got) != "token-secret" {
		t.Fatal(got, err)
	}
	if _, err := b.Open(s, "target:2"); err == nil {
		t.Fatal("sealed value must be bound to its row")
	}
	// reopening with the same file decrypts; a different key must not
	b2, created, _ := OpenBox(dir)
	if created {
		t.Fatal("must reuse the key")
	}
	if _, err := b2.Open(s, "target:1"); err != nil {
		t.Fatal(err)
	}
	other, _, _ := OpenBox(t.TempDir())
	if _, err := other.Open(s, "target:1"); err == nil {
		t.Fatal("different master key must fail")
	}
}

func TestVaultExpiryAndWipe(t *testing.T) {
	v := NewVault()
	now := time.Now()
	v.now = func() time.Time { return now }
	src := []byte("root passphrase one two three four")
	v.Put("t1", src, time.Minute)
	Zero(src) // the caller's copy is zeroed; the vault keeps its own
	var seen []byte
	if err := v.With("t1", func(s []byte) error { seen = append(seen, s...); return nil }); err != nil || !bytes.Equal(seen, []byte("root passphrase one two three four")) {
		t.Fatal(err, string(seen))
	}
	now = now.Add(2 * time.Minute)
	if err := v.With("t1", func([]byte) error { return nil }); err != ErrNoCredential {
		t.Fatal("expired credential must not be usable:", err)
	}
	v.Reap()
	if v.Has("t1") {
		t.Fatal("reap must remove it")
	}
	v.Put("a", []byte("x"), time.Hour)
	v.Put("b", []byte("y"), time.Hour)
	v.WipeAll()
	if v.Has("a") || v.Has("b") {
		t.Fatal("wipeall")
	}
}

func TestVaultWipeZeroesBuffer(t *testing.T) {
	v := NewVault()
	v.Put("k", []byte("secret-material-1234567890"), time.Hour)
	v.mu.RLock()
	buf := v.m["k"].secret
	v.mu.RUnlock()
	v.Wipe("k")
	for _, c := range buf {
		if c != 0 {
			t.Fatal("buffer not zeroed")
		}
	}
}
