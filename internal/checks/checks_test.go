package checks

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"golang.org/x/crypto/ssh"
)

func fp(s *httptest.Server) string {
	sum := sha256.Sum256(s.Certificate().Raw)
	return hex.EncodeToString(sum[:])
}

func TestProxmox(t *testing.T) {
	var gotAuth string
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/api2/json/nodes/homelab/apt/update" {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte(`{"data":[
		 {"Package":"proxmox-kernel-6.14","OldVersion":"6.14.8-1","Version":"6.14.11-2","Origin":"Proxmox","Title":"k"},
		 {"Package":"libc6","OldVersion":"2.41-1","Version":"2.41-2","Origin":"Debian","Title":"c"}]}`))
	}))
	defer s.Close()
	r := Proxmox(context.Background(), HTTPClient(PinnedTLS(fp(s)), 5e9), s.URL, "homelab", "updmon@pve!ro", "sekret")
	if r.Err != nil || len(r.Pending) != 2 || len(r.Notes) != 1 {
		t.Fatalf("%+v", r)
	}
	if gotAuth != "PVEAPIToken=updmon@pve!ro=sekret" {
		t.Fatal(gotAuth)
	}
	// wrong pin must fail
	r = Proxmox(context.Background(), HTTPClient(PinnedTLS("00"), 5e9), s.URL, "homelab", "a", "b")
	if r.Err == nil || !strings.Contains(r.Err.Error(), "pinned") {
		t.Fatalf("pin not enforced: %v", r.Err)
	}
}

func TestProxmox403(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) }))
	defer s.Close()
	r := Proxmox(context.Background(), s.Client(), s.URL, "homelab", "a", "b")
	if r.Err == nil || !strings.Contains(r.Err.Error(), "Sys.Audit") {
		t.Fatal(r.Err)
	}
}

func TestHomeAssistant(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`[
		{"entity_id":"light.x","state":"on","attributes":{}},
		{"entity_id":"update.home_assistant_core_update","state":"on","attributes":{"friendly_name":"HA Core","installed_version":"2026.11.3","latest_version":"2026.12.0","release_url":"https://x/rn"}},
		{"entity_id":"update.some_addon_update","state":"off","attributes":{"installed_version":"1","latest_version":"1"}},
		{"entity_id":"update.skipme","state":"on","attributes":{"installed_version":"1","latest_version":"2","skipped_version":"2"}}]`))
	}))
	defer s.Close()
	r := HomeAssistant(context.Background(), s.Client(), s.URL, "tok")
	if r.Err != nil || len(r.Pending) != 1 || r.Pending[0] != "HA Core 2026.11.3 -> 2026.12.0" {
		t.Fatalf("%+v", r)
	}
}

func truenasServer(status string) *httptest.Server {
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/current" {
			w.WriteHeader(404)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			var m struct {
				ID     int
				Method string
				Params []any
			}
			if wsjson.Read(r.Context(), c, &m) != nil {
				return
			}
			var res any
			switch m.Method {
			case "auth.login_with_api_key":
				res = m.Params[0] == "1-goodkey"
			case "update.status":
				res = json.RawMessage(status)
			}
			wsjson.Write(r.Context(), c, map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": res})
		}
	}))
}

func TestTrueNAS(t *testing.T) {
	cases := map[string]struct {
		json      string
		avail     string
		wantError string
	}{
		"new":      {`{"code":"NORMAL","status":{"current_version":{"train":"TrueNAS-25.10","profile":"GENERAL","matches_profile":true},"new_version":{"version":"25.10.2","release_notes_url":"https://rn"}}}`, "25.10.2", ""},
		"uptodate": {`{"code":"NORMAL","status":{"current_version":{"train":"TrueNAS-25.10","profile":"GENERAL","matches_profile":true},"new_version":null}}`, "", ""},
		"error":    {`{"code":"ERROR","status":null,"error":{"errname":"ENONET","reason":"no network"}}`, "", "ENONET"},
	}
	for n, c := range cases {
		s := truenasServer(c.json)
		url := "wss" + strings.TrimPrefix(s.URL, "https") + "/api/current"
		r := TrueNAS(context.Background(), PinnedTLS(fp(s)), url, "1-goodkey")
		if r.Available != c.avail || (c.wantError == "") != (r.Err == nil) || (r.Err != nil && !strings.Contains(r.Err.Error(), c.wantError)) {
			t.Errorf("%s: %+v", n, r)
		}
		s.Close()
	}
	s := truenasServer(cases["new"].json)
	defer s.Close()
	r := TrueNAS(context.Background(), PinnedTLS(fp(s)), "wss"+strings.TrimPrefix(s.URL, "https")+"/api/current", "1-badkey")
	if r.Err == nil || !strings.Contains(r.Err.Error(), "rejected") {
		t.Errorf("bad key: %+v", r)
	}
	_ = tls.VersionTLS12
}

func TestAptOverSSH(t *testing.T) {
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)
	_, cliPriv, _ := ed25519.GenerateKey(rand.Reader)
	cliSigner, _ := ssh.NewSignerFromKey(cliPriv)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if string(k.Marshal()) == string(cliSigner.PublicKey().Marshal()) {
			return nil, nil
		}
		return nil, net.ErrClosed
	}}
	cfg.AddHostKey(hostSigner)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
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
					c, rq, _ := ch.Accept()
					go func() {
						for r := range rq {
							if r.Type != "exec" {
								r.Reply(false, nil)
								continue
							}
							cmd := string(r.Payload[4:])
							r.Reply(true, nil)
							code := byte(0)
							switch {
							case strings.Contains(cmd, "apt list"):
								c.Write([]byte("Listing...\ndocker-ce/bookworm 5:28.3.0-1 amd64 [upgradable from: 5:28.2.2-1]\ntailscale/stable 1.90.1 amd64 [upgradable from: 1.88.0]\n"))
							case strings.Contains(cmd, "reboot-required"):
								code = 0
							}
							c.SendRequest("exit-status", false, []byte{0, 0, 0, code})
							c.Close()
						}
					}()
				}
			}()
		}
	}()
	r := Apt(context.Background(), ln.Addr().String(), "updmon", cliSigner, hostSigner.PublicKey())
	if r.Err != nil || len(r.Pending) != 2 || r.Pending[1] != "tailscale 1.88.0 -> 1.90.1" || len(r.Notes) != 1 {
		t.Fatalf("%+v", r)
	}
	// wrong host key must be refused
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	os, _ := ssh.NewSignerFromKey(other)
	if r := Apt(context.Background(), ln.Addr().String(), "updmon", cliSigner, os.PublicKey()); r.Err == nil {
		t.Fatal("host key pin not enforced")
	}
}

func TestNewerPinnedTags(t *testing.T) {
	tags := []string{"latest", "v1.100.0", "v1.119.1", "v1.119.0", "v1.120.0-rc.1", "v2.0.0", "v1.119.1-alpine", "2.19.0", "main", "16.1-alpine", "16.4-alpine", "19.0-alpine"}
	if same, all := NewerPinnedTags("v1.100.0", tags); same != "v1.119.1" || all != "v2.0.0" {
		t.Fatal(same, all)
	}
	if same, all := NewerPinnedTags("v1.119.1-alpine", tags); same != "" || all != "" {
		t.Fatal("suffix variant should not jump:", same, all)
	}
	if same, all := NewerPinnedTags("16.1-alpine", tags); same != "16.4-alpine" || all != "19.0-alpine" {
		t.Fatal(same, all)
	}
	if same, all := NewerPinnedTags("2.19.0", tags); same != "" || all != "" {
		t.Fatal(same, all)
	}
}
