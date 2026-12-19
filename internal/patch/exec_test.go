package patch

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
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
