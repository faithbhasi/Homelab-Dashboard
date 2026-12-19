package e2e

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"golang.org/x/crypto/ssh"
)

// world is every system updmon talks to, as fakes whose answers the test can change.
type world struct {
	t *testing.T

	// Proxmox
	pveToken string       // "id=secret" expected
	pvePkgs  atomic.Value // []string "Package|old|new"
	pveFail  atomic.Bool
	pve      *httptest.Server
	// TrueNAS
	tnKey string
	tnNew atomic.Value // string version or ""
	tn    *httptest.Server
	// Home Assistant
	haToken   string
	haUpdates atomic.Value // [][3]string name, installed, latest
	ha        *httptest.Server
	// Docker proxy + registry
	dockerDigest atomic.Value // digest registry reports
	docker       *httptest.Server
	registry     *httptest.Server
	// Linux (monitor key) and admin SSH (patching)
	lin   *sshFake
	admin *sshFake
	// webhook receiver
	hookMu   sync.Mutex
	hooks    []string
	hookFail atomic.Int32 // number of upcoming deliveries to refuse
	hook     *httptest.Server
}

func newWorld(t *testing.T) *world {
	w := &world{t: t}
	w.pvePkgs.Store([]string{"libc6|2.41-1|2.41-2", "proxmox-kernel-6.14|6.14.8-1|6.14.11-2"})
	w.tnNew.Store("25.10.2")
	w.haUpdates.Store([][3]string{{"HA Core", "2026.11.3", "2026.12.0"}})
	w.dockerDigest.Store("sha256:" + strings.Repeat("b", 64))

	w.pve = httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken="+w.pveToken || w.pveFail.Load() {
			rw.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api2/json/nodes/homelab/apt/update":
			var rows []map[string]string
			for _, p := range w.pvePkgs.Load().([]string) {
				f := strings.Split(p, "|")
				rows = append(rows, map[string]string{"Package": f[0], "OldVersion": f[1], "Version": f[2], "Origin": "Debian"})
			}
			json.NewEncoder(rw).Encode(map[string]any{"data": rows})
		case "/api2/json/cluster/resources":
			rw.Write([]byte(`{"data":[{"type":"node","node":"homelab","status":"online","cpu":0.07,"mem":8000000000,"maxmem":34359738368,"disk":1000,"maxdisk":2000,"uptime":99999},
			 {"type":"qemu","vmid":102,"name":"truenas","status":"running","cpu":0.25,"mem":4000000000,"maxmem":8000000000,"maxdisk":34359738368,"uptime":5000},
			 {"type":"lxc","vmid":103,"name":"tailscale","status":"stopped"}]}`))
		default:
			rw.WriteHeader(404)
		}
	}))
	t.Cleanup(w.pve.Close)

	w.tn = httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(rw, r, nil)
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
				res = len(m.Params) > 0 && m.Params[0] == w.tnKey
			case "update.status":
				nv := "null"
				if v := w.tnNew.Load().(string); v != "" {
					nv = fmt.Sprintf(`{"version":%q,"release_notes_url":"https://rn"}`, v)
				}
				res = json.RawMessage(`{"code":"NORMAL","status":{"current_version":{"train":"TrueNAS-25.10","profile":"GENERAL","matches_profile":true},"new_version":` + nv + `}}`)
			case "pool.query":
				res = json.RawMessage(`[{"name":"tank","status":"ONLINE","size":8000000000000,"allocated":2000000000000}]`)
			}
			wsjson.Write(r.Context(), c, map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": res})
		}
	}))
	t.Cleanup(w.tn.Close)

	w.ha = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+w.haToken {
			rw.WriteHeader(401)
			return
		}
		var ents []map[string]any
		ents = append(ents, map[string]any{"entity_id": "light.kitchen", "state": "on", "attributes": map[string]any{}})
		for i, u := range w.haUpdates.Load().([][3]string) {
			ents = append(ents, map[string]any{"entity_id": fmt.Sprintf("update.u%d", i), "state": "on",
				"attributes": map[string]any{"friendly_name": u[0], "installed_version": u[1], "latest_version": u[2]}})
		}
		json.NewEncoder(rw).Encode(ents)
	}))
	t.Cleanup(w.ha.Close)

	// registry: HEAD /v2/app/manifests/latest returns the digest
	w.registry = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v2/app/manifests/") {
			d := w.dockerDigest.Load().(string)
			rw.Header().Set("Docker-Content-Digest", d)
			rw.Header().Set("Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
			rw.Header().Set("Content-Length", "10")
			return
		}
		rw.WriteHeader(404)
	}))
	t.Cleanup(w.registry.Close)
	regHost := strings.TrimPrefix(w.registry.URL, "http://")
	oldDigest := "sha256:" + strings.Repeat("a", 64)
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", func(rw http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(rw, `[{"Id":"aaaaaaaaaaaaaaaa","Names":["/myapp"],"Image":"%s/app:latest","ImageID":"sha256:i1","State":"running"}]`, regHost)
	})
	mux.HandleFunc("/info", func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(`{"MemTotal":10737418240,"NCPU":4,"LiveRestoreEnabled":true,"ServerVersion":"28.3.0"}`))
	})
	mux.HandleFunc("/images/", func(rw http.ResponseWriter, r *http.Request) {
		json.NewEncoder(rw).Encode(map[string]any{"RepoDigests": []string{regHost + "/app@" + oldDigest}})
	})
	mux.HandleFunc("/containers/aaaaaaaaaaaaaaaa/stats", func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(`{"cpu_stats":{"cpu_usage":{"total_usage":2000},"system_cpu_usage":100000},"precpu_stats":{"cpu_usage":{"total_usage":1000},"system_cpu_usage":50000},"memory_stats":{"usage":300000000,"limit":536870912,"stats":{"inactive_file":50000000}}}`))
	})
	w.docker = httptest.NewServer(mux)
	t.Cleanup(w.docker.Close)

	w.hook = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if w.hookFail.Load() > 0 {
			w.hookFail.Add(-1)
			rw.WriteHeader(http.StatusBadGateway)
			return
		}
		w.hookMu.Lock()
		w.hooks = append(w.hooks, string(b))
		w.hookMu.Unlock()
	}))
	t.Cleanup(w.hook.Close)

	w.lin = newSSH(t, "updmon")
	w.admin = newSSH(t, "root")
	return w
}

func (w *world) hookBodies() []string {
	w.hookMu.Lock()
	defer w.hookMu.Unlock()
	return append([]string(nil), w.hooks...)
}

func (w *world) hostPort(s *httptest.Server) string {
	return strings.TrimPrefix(strings.TrimPrefix(s.URL, "https://"), "http://")
}

func (w *world) tlsFP(s *httptest.Server) string {
	sum := sha256.Sum256(s.Certificate().Raw)
	return hex.EncodeToString(sum[:])
}

// sshFake is an SSH server accepting one client key for one user and recording every command.
type sshFake struct {
	Addr      string
	ClientPEM string
	HostFP    string
	mu        sync.Mutex
	cmds      []string
	handler   func(cmd string) (string, byte)
}

func (s *sshFake) Commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.cmds...)
}

func newSSH(t *testing.T, user string) *sshFake {
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)
	cliPub, cliPriv, _ := ed25519.GenerateKey(rand.Reader)
	cliSigner, _ := ssh.NewSignerFromKey(cliPriv)
	_ = cliPub
	blk, _ := ssh.MarshalPrivateKey(cliPriv, "")
	s := &sshFake{ClientPEM: string(pem.EncodeToMemory(blk)), HostFP: ssh.FingerprintSHA256(hostSigner.PublicKey())}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if c.User() == user && string(k.Marshal()) == string(cliSigner.PublicKey().Marshal()) {
			return nil, nil
		}
		return nil, fmt.Errorf("denied")
	}}
	cfg.AddHostKey(hostSigner)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s.Addr = ln.Addr().String()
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
							s.mu.Lock()
							s.cmds = append(s.cmds, cmd)
							h := s.handler
							s.mu.Unlock()
							out, code := "", byte(0)
							if h != nil {
								out, code = h(cmd)
							}
							n, werr := c.Write([]byte(out))
							if os.Getenv("E2E_DEBUG") != "" {
								fmt.Fprintf(os.Stderr, "ssh-fake cmd=%q out=%q wrote=%d err=%v code=%d\n", cmd, out, n, werr, code)
							}
							c.SendRequest("exit-status", false, []byte{0, 0, 0, code})
							c.CloseWrite() // EOF, as a real sshd sends before closing
							c.Close()
						}
					}()
				}
			}()
		}
	}()
	return s
}

var _ = x509.Certificate{}
