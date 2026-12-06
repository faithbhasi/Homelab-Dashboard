package checks

import (
	"net"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// sshServer runs a tiny SSH server that accepts one client key and answers exec
// requests with handler(cmd) -> (stdout, exit status).
func sshServer(t *testing.T, host, client ssh.Signer, handler func(string) (string, byte)) (addr string, stop func()) {
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if string(k.Marshal()) == string(client.PublicKey().Marshal()) {
			return nil, nil
		}
		return nil, net.ErrClosed
	}}
	cfg.AddHostKey(host)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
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
							cmd := string(r.Payload[4:])
							r.Reply(true, nil)
							out, code := handler(cmd)
							c.Write([]byte(out))
							c.SendRequest("exit-status", false, []byte{0, 0, 0, code})
							c.Close()
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().String(), func() { ln.Close() }
}

var _ = strings.Contains
