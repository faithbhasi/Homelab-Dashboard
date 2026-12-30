package patch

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

func TestSilentMachineCannotHoldUpALogin(t *testing.T) {
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	host, _ := ssh.NewSignerFromKey(k)
	for name, signsIn := range map[string]bool{"before the sign-in": false, "after the sign-in": true} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if !signsIn {
				io.Copy(io.Discard, c)
				return
			}
			cfg := &ssh.ServerConfig{NoClientAuth: true}
			cfg.AddHostKey(host)
			ssh.NewServerConn(c, cfg) // nobody reads its channels, so no session ever opens
		}()
		done := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			ex, err := DialSSH(ctx, ln.Addr().String(), host.PublicKey(), Cred{User: "root", Password: []byte("x")})
			if err == nil {
				defer ex.Close()
				_, err = ex.Root(ctx, "true")
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: a machine that never answered ran a command", name)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: never ended", name)
		}
	}
}
