package checks

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"golang.org/x/crypto/ssh"
)

func fakeRegistry(t *testing.T) {
	oldD, oldL := DigestFn, ListTagsFn
	t.Cleanup(func() { DigestFn, ListTagsFn = oldD, oldL })
	DigestFn = func(_ context.Context, ref string) (string, error) {
		switch {
		case strings.HasPrefix(ref, "adguard/adguardhome"):
			return "sha256:NEW", nil
		case strings.HasPrefix(ref, "corentinth/it-tools"):
			return "sha256:SAME", nil
		}
		return "", errors.New("registry unreachable")
	}
	ListTagsFn = func(_ context.Context, repo string) ([]string, error) {
		if strings.Contains(repo, "immich") {
			return []string{"v1.100.0", "v1.119.1", "v2.0.0", "release"}, nil
		}
		return nil, errors.New("no such repo")
	}
}

func TestDockerViaSocketProxy(t *testing.T) {
	fakeRegistry(t)
	tagCache = map[string]cachedTags{}
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[
		 {"Id":"aaaaaaaaaaaaaaaa","Names":["/adguard"],"Image":"adguard/adguardhome:latest","ImageID":"sha256:i1","State":"running"},
		 {"Id":"bbbbbbbbbbbbbbbb","Names":["/it-tools"],"Image":"corentinth/it-tools:latest","ImageID":"sha256:i2","State":"running"},
		 {"Id":"cccccccccccccccc","Names":["/immich_server"],"Image":"ghcr.io/immich-app/immich-server:v1.100.0","ImageID":"sha256:i3","State":"exited"},
		 {"Id":"dddddddddddddddd","Names":["/mystery"],"Image":"sha256:deadbeef","ImageID":"sha256:i4","State":"running"},
		 {"Id":"eeeeeeeeeeeeeeee","Names":["/private"],"Image":"registry.local/app:latest","ImageID":"sha256:i5","State":"running"}]`))
	})
	mux.HandleFunc("/info", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"MemTotal":10737418240,"NCPU":4,"LiveRestoreEnabled":false,"ServerVersion":"28.3.0"}`))
	})
	repo := map[string]string{"i1": "adguard/adguardhome@sha256:OLD", "i2": "corentinth/it-tools@sha256:SAME"}
	mux.HandleFunc("/images/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/images/sha256:"), "/json")
		json.NewEncoder(w).Encode(map[string]any{"RepoDigests": []string{repo[id]}})
	})
	mux.HandleFunc("/containers/aaaaaaaaaaaaaaaa/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"cpu_stats":{"cpu_usage":{"total_usage":2000},"system_cpu_usage":100000},"precpu_stats":{"cpu_usage":{"total_usage":1000},"system_cpu_usage":50000},
		 "memory_stats":{"usage":300000000,"limit":536870912,"stats":{"inactive_file":50000000}}}`))
	})
	mux.HandleFunc("/containers/bbbbbbbbbbbbbbbb/stats", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) })
	s := httptest.NewServer(mux)
	defer s.Close()

	r := Docker(context.Background(), s.Client(), s.URL, DockerOpts{ManualOnly: map[string]bool{"immich_server": true}, Stats: true})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	want := []string{
		"adguard: newer image behind adguard/adguardhome:latest",
		"immich_server: v1.100.0 -> v1.119.1 (manual only: read the release notes first)",
	}
	if strings.Join(r.Pending, "|") != strings.Join(want, "|") {
		t.Fatalf("pending = %q", r.Pending)
	}
	joined := strings.Join(r.Notes, "\n")
	for _, need := range []string{"live-restore: disabled", "immich_server: major version available: v2.0.0", "private: could not check registry.local/app:latest", "usage unavailable for 3 containers"} {
		if !strings.Contains(joined, need) {
			t.Errorf("missing note %q in\n%s", need, joined)
		}
	}
	var ag *Resource
	for i := range r.Resources {
		if r.Resources[i].Name == "adguard" {
			ag = &r.Resources[i]
		}
	}
	if ag == nil || ag.MemUsed != 250000000 || ag.MemMax != 536870912 || int(ag.CPUPct) != 2 {
		t.Fatalf("adguard stats: %+v", ag)
	}
	if len(r.Resources) != 5 {
		t.Fatalf("every container is listed, got %d", len(r.Resources))
	}
}

func TestDockerProxyBlocksSection(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) }))
	defer s.Close()
	r := Docker(context.Background(), s.Client(), s.URL, DockerOpts{})
	if r.Err == nil || !strings.Contains(r.Err.Error(), "CONTAINERS=1") {
		t.Fatal(r.Err)
	}
}

func TestProxmoxResources(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/json/nodes/homelab/apt/update":
			w.Write([]byte(`{"data":[]}`))
		case "/api2/json/cluster/resources":
			w.Write([]byte(`{"data":[
			 {"type":"node","node":"homelab","status":"online","cpu":0.07,"mem":8000000000,"maxmem":34359738368,"disk":1,"maxdisk":2,"uptime":999},
			 {"type":"qemu","vmid":102,"name":"truenas","status":"running","cpu":0.25,"mem":4,"maxmem":8,"disk":0,"maxdisk":34359738368,"uptime":50},
			 {"type":"lxc","vmid":103,"name":"tailscale","status":"stopped"},
			 {"type":"storage","storage":"local-lvm","node":"homelab","status":"available","disk":10,"maxdisk":100},
			 {"type":"sdn","id":"x"}]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	r := ProxmoxCheck(context.Background(), s.Client(), s.URL, "homelab", "a@pve!b", "c")
	if r.Err != nil || len(r.Resources) != 4 {
		t.Fatalf("%+v", r)
	}
	if r.Resources[1].Name != "truenas (102)" || int(r.Resources[1].CPUPct) != 25 || r.Resources[3].Type != "storage" {
		t.Fatalf("%+v", r.Resources)
	}
	// the apt list still works when resources are denied
	s2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/apt/update") {
			w.Write([]byte(`{"data":[{"Package":"libc6","OldVersion":"1","Version":"2"}]}`))
			return
		}
		w.WriteHeader(403)
	}))
	defer s2.Close()
	r = ProxmoxCheck(context.Background(), s2.Client(), s2.URL, "homelab", "a", "b")
	if r.Err != nil || len(r.Pending) != 1 || !strings.Contains(strings.Join(r.Notes, ""), "status and usage unavailable") {
		t.Fatalf("%+v", r)
	}
}

func TestTrueNASPools(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _ := websocket.Accept(w, r, nil)
		defer c.CloseNow()
		for {
			var m struct {
				ID     int
				Method string
			}
			if wsjson.Read(r.Context(), c, &m) != nil {
				return
			}
			var res any
			switch m.Method {
			case "auth.login_with_api_key":
				res = true
			case "update.status":
				res = json.RawMessage(`{"code":"NORMAL","status":{"current_version":{"train":"T"},"new_version":null}}`)
			case "pool.query":
				res = json.RawMessage(`[{"name":"tank","status":"ONLINE","healthy":false,"size":7998994448384,"allocated":2000000000000}]`)
			}
			wsjson.Write(r.Context(), c, map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": res})
		}
	}))
	defer s.Close()
	r := TrueNAS(context.Background(), PinnedTLS(fp(s)), "wss"+strings.TrimPrefix(s.URL, "https")+"/api/current", "1-k")
	if r.Err != nil || len(r.Resources) != 1 || r.Resources[0].Status != "ONLINE (not healthy)" || r.Resources[0].DiskMax != 7998994448384 {
		t.Fatalf("%+v", r)
	}
}

func TestCertNote(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer s.Close()
	// httptest certs are valid for years, so no warning at 21 days; a huge window triggers it
	if n := CertNote(context.Background(), s.URL, 21); n != "" {
		t.Fatal(n)
	}
	if n := CertNote(context.Background(), s.URL, 100000); !strings.Contains(n, "expires in") {
		t.Fatal(n)
	}
	if CertNote(context.Background(), "http://plain", 21) != "" {
		t.Fatal("plain http has no certificate")
	}
	_ = time.Now
}

func TestScanHostKeyAndAptKey(t *testing.T) {
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)
	cliPub, cliPriv, _ := ed25519.GenerateKey(rand.Reader)
	cliSigner, _ := ssh.NewSignerFromKey(cliPriv)
	_ = cliPub
	addr, stop := sshServer(t, hostSigner, cliSigner, func(cmd string) (string, byte) {
		switch {
		case strings.Contains(cmd, "apt-get update"):
			return "", 1 // no sudo rule
		case strings.Contains(cmd, "apt list"):
			return "libc6/stable 2.41-2 amd64 [upgradable from: 2.41-1]\n", 0
		case strings.HasPrefix(cmd, "df"):
			return "/dev/sda1 100000000000 40000000000 60000000000 40% /\n", 0
		case strings.Contains(cmd, "/proc/stat"):
			return "1000 9000\n1025 9075\n", 0
		case strings.Contains(cmd, "MemTotal"):
			return "8000000\n2000000\n", 0
		case strings.Contains(cmd, "/proc/uptime"):
			return "86400\n", 0
		case strings.Contains(cmd, "reboot-required"):
			return "", 1
		}
		return "", 0
	})
	defer stop()
	k, err := ScanHostKey(context.Background(), addr)
	if err != nil || string(k.Marshal()) != string(hostSigner.PublicKey().Marshal()) {
		t.Fatal(err)
	}
	line, fpr := HostKeyLine(k)
	if !strings.HasPrefix(line, "ssh-ed25519 ") || !strings.HasPrefix(fpr, "SHA256:") {
		t.Fatal(line, fpr)
	}
	blk, _ := ssh.MarshalPrivateKey(cliPriv, "")
	keyPEM := pem.EncodeToMemory(blk)
	r := AptKey(context.Background(), addr, "updmon", keyPEM, line, true)
	if r.Err != nil || len(r.Pending) != 1 {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(strings.Join(r.Notes, ""), "could not refresh package lists") {
		t.Fatalf("notes %q", r.Notes)
	}
	h := r.Resources[0]
	if h.DiskUsed != 40000000000 || h.MemMax != 8000000*1024 || h.MemUsed != 6000000*1024 || h.Uptime != 86400 || h.CPUPct != 25 {
		t.Fatalf("%+v", h)
	}
	// a changed host key must be refused
	other, _ := ssh.NewSignerFromKey(hostPriv)
	_ = other
	bad := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBhKqXm3m1yS4VdQhV6QmQ0y4xJ0Zr3m7sS1x3m5eA2N"
	if r := AptKey(context.Background(), addr, "updmon", keyPEM, bad, false); r.Err == nil {
		t.Fatal("wrong pinned host key must fail")
	}
}
