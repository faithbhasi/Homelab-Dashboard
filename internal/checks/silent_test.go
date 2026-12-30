package checks

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// within fails the test when f is still busy after d: a check that never ends stops every later check.
func within(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s never ended", what)
	}
}

func testSigner(t *testing.T) ssh.Signer {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := ssh.NewSignerFromKey(k)
	return s
}

// silentServer accepts connections. With a host key it lets anyone sign in, and then never answers anything.
func silentServer(t *testing.T, host ssh.Signer) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if host == nil {
				go io.Copy(io.Discard, c)
				continue
			}
			cfg := &ssh.ServerConfig{NoClientAuth: true}
			cfg.AddHostKey(host)
			go ssh.NewServerConn(c, cfg) // nobody reads its channels, so no session ever opens
		}
	}()
	return ln.Addr().String()
}

func TestSilentMachineCannotHoldUpACheck(t *testing.T) {
	host := testSigner(t)
	for name, addr := range map[string]string{"before the sign-in": silentServer(t, nil), "after the sign-in": silentServer(t, host)} {
		within(t, 5*time.Second, name, func() {
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			if r := AptWith(ctx, addr, "lh", testSigner(t), host.PublicKey(), true); r.Err == nil {
				t.Errorf("%s: a machine that never answered passed its check", name)
			}
		})
	}
	within(t, 5*time.Second, "reading a host key", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		if _, err := ScanHostKey(ctx, silentServer(t, nil)); err == nil {
			t.Error("a key from a machine that sent none")
		}
	})
}
