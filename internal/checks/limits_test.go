package checks

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestAMachineCannotFillTheMemory(t *testing.T) {
	key := func() ssh.Signer {
		_, p, _ := ed25519.GenerateKey(rand.Reader)
		s, _ := ssh.NewSignerFromKey(p)
		return s
	}
	host, client := key(), key()
	huge := strings.Repeat("libc6/stable 2.36-9+deb12u9 amd64 [upgradable from: 2.36-9+deb12u8]\n", 200000) // 13 MB
	addr, stop := sshServer(t, host, client, func(cmd string) (string, byte) {
		if strings.Contains(cmd, "apt list") {
			return huge, 0
		}
		return "", 0
	})
	defer stop()
	r := AptWith(context.Background(), addr, "lh", client, host.PublicKey(), false)
	if r.Err == nil || !strings.Contains(r.Err.Error(), "too much") || len(r.Pending) != 0 {
		t.Fatalf("%d updates, error %v", len(r.Pending), r.Err)
	}
}

func TestARegistryCannotFillTheMemory(t *testing.T) {
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/tags/list") {
			return
		}
		w.Write([]byte(`{"name":"x","tags":["1.0"`))
		part := []byte(strings.Repeat(`,"1.2.3"`, 1<<17)) // 1 MB
		for range 40 {
			if _, err := w.Write(part); err != nil {
				return
			}
		}
		w.Write([]byte(`]}`))
	}))
	defer reg.Close()
	tags, err := ListTagsFn(context.Background(), strings.TrimPrefix(reg.URL, "http://")+"/x")
	if err == nil {
		t.Fatalf("%d tags taken in", len(tags))
	}
}
