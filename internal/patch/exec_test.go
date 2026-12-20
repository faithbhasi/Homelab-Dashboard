package patch

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// Regression: stdout and stderr share one buffer in Root. Copying both with io.Copy used to
// race on bytes.Buffer.ReadFrom and lose the output now and then, which made a healthy
// arm look like "timer not found".
func TestRootKeepsAllOutput(t *testing.T) {
	_, hp, _ := ed25519.GenerateKey(rand.Reader)
	hs, _ := ssh.NewSignerFromKey(hp)
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(hs)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					c, rq, err := ch.Accept()
					if err != nil {
						continue
					}
					go func() {
						for r := range rq {
							if r.Type != "exec" {
								r.Reply(false, nil)
								continue
							}
							r.Reply(true, nil)
							c.Write([]byte("timer listed\n"))
							c.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
							c.CloseWrite()
							c.Close()
						}
					}()
				}
			}()
		}
	}()
	ex, err := DialSSH(context.Background(), ln.Addr().String(), hs.PublicKey(), Cred{User: "root", Password: []byte("x")})
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	for i := 0; i < 300; i++ {
		out, err := ex.Root(context.Background(), "echo hi")
		if err != nil || out != "timer listed\n" {
			t.Fatalf("round %d: out=%q err=%v", i, out, err)
		}
	}
}

// authServer starts an SSH server with the given auth config and returns its address and host key.
func authServer(t *testing.T, mod func(*ssh.ServerConfig)) (string, ssh.PublicKey) {
	_, hp, _ := ed25519.GenerateKey(rand.Reader)
	hs, _ := ssh.NewSignerFromKey(hp)
	cfg := &ssh.ServerConfig{}
	cfg.AddHostKey(hs)
	mod(cfg)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				if c, chans, reqs, err := ssh.NewServerConn(nc, cfg); err == nil {
					go ssh.DiscardRequests(reqs)
					go func() {
						for ch := range chans {
							ch.Reject(ssh.Prohibited, "no")
						}
					}()
					_ = c
				}
			}()
		}
	}()
	return ln.Addr().String(), hs.PublicKey()
}

func TestDialSSHAnswersKeyboardInteractive(t *testing.T) {
	addr, hk := authServer(t, func(c *ssh.ServerConfig) {
		c.KeyboardInteractiveCallback = func(_ ssh.ConnMetadata, ch ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			a, err := ch("", "", []string{"Password: "}, []bool{false})
			if err != nil || len(a) != 1 || a[0] != "pw" {
				return nil, errors.New("denied")
			}
			return nil, nil
		}
	})
	ex, err := DialSSH(context.Background(), addr, hk, Cred{User: "faith", Password: []byte("pw")})
	if err != nil {
		t.Fatalf("keyboard-interactive only server: %v", err)
	}
	ex.Close()
}

func TestDialSSHExplainsRefusals(t *testing.T) {
	addr, hk := authServer(t, func(c *ssh.ServerConfig) {
		c.PasswordCallback = func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, errors.New("no") }
	})
	_, err := DialSSH(context.Background(), addr, hk, Cred{User: "faith", Password: []byte("wrong")})
	if err == nil || !strings.Contains(err.Error(), "refused this password") {
		t.Fatalf("wrong password: %v", err)
	}
	addr, hk = authServer(t, func(c *ssh.ServerConfig) {
		c.PublicKeyCallback = func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, errors.New("no") }
	})
	_, err = DialSSH(context.Background(), addr, hk, Cred{User: "faith", Password: []byte("x")})
	if err == nil || !strings.Contains(err.Error(), "does not allow password logins") {
		t.Fatalf("keys-only server: %v", err)
	}
}

func TestExecutorKeepsItsOwnPasswordForSudo(t *testing.T) {
	addr, hk := authServer(t, func(c *ssh.ServerConfig) {
		c.PasswordCallback = func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }
	})
	pw := []byte("s3cret pass")
	ex, err := DialSSH(context.Background(), addr, hk, Cred{User: "faith", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	for i := range pw { // what the callers do right after dialling
		pw[i] = 0
	}
	if got := string(ex.(*sshExec).cred.Password); got != "s3cret pass" {
		t.Fatalf("sudo would be given %q instead of the password", got)
	}
	ex.Close()
}
