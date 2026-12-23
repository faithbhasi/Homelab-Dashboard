package checks

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestAptReadsWhenPackagesWereLastUpgraded(t *testing.T) {
	key := func() ssh.Signer {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		s, _ := ssh.NewSignerFromKey(k)
		return s
	}
	host, client := key(), key()
	history := "1765594800\n"
	addr, stop := sshServer(t, host, client, func(cmd string) (string, byte) {
		if strings.Contains(cmd, "/var/log/apt/history.log") {
			return history, 0
		}
		return "", 0
	})
	defer stop()
	if r := AptWith(context.Background(), addr, "lh", client, host.PublicKey(), false); r.Patched.Unix() != 1765594800 {
		t.Errorf("patched %v", r.Patched)
	}
	history = ""
	if r := AptWith(context.Background(), addr, "lh", client, host.PublicKey(), false); !r.Patched.IsZero() {
		t.Error("no history means unknown")
	}
}

func TestProxmoxGuestsBringTheirAddresses(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/json/nodes/pve/apt/update":
			w.Write([]byte(`{"data":[]}`))
		case "/api2/json/cluster/resources":
			w.Write([]byte(`{"data":[{"type":"node","node":"pve","status":"online"},{"type":"qemu","name":"docker","vmid":101,"node":"pve","status":"running"},{"type":"lxc","name":"dns","vmid":102,"node":"pve","status":"running"},{"type":"qemu","name":"off","vmid":103,"node":"pve","status":"stopped"}]}`))
		case "/api2/json/nodes/pve/qemu/101/agent/network-get-interfaces":
			w.Write([]byte(`{"data":{"result":[{"name":"lo","ip-addresses":[{"ip-address":"127.0.0.1"}]},{"name":"eth0","ip-addresses":[{"ip-address":"192.0.2.50"},{"ip-address":"fe80::1"}]},{"name":"docker0","ip-addresses":[{"ip-address":"172.17.0.1"}]}]}}`))
		case "/api2/json/nodes/pve/lxc/102/interfaces":
			w.Write([]byte(`{"data":[{"name":"lo","inet":"127.0.0.1/8"},{"name":"eth0","inet":"192.0.2.53/24","inet6":"fe80::2/64"}]}`))
		default:
			if strings.Contains(r.URL.Path, "/103/") {
				t.Error("a stopped guest has no addresses to ask for")
			}
			http.Error(w, "no", 403)
		}
	}))
	defer s.Close()
	r := ProxmoxCheck(context.Background(), s.Client(), s.URL, "pve", "a@pve!b", "c")
	if r.Err != nil || len(r.Found) != 3 {
		t.Fatalf("%v %+v", r.Err, r.Found)
	}
	if !slices.Equal(r.Found[0].Addrs, []string{"192.0.2.50", "172.17.0.1"}) || !slices.Equal(r.Found[1].Addrs, []string{"192.0.2.53"}) || r.Found[0].Node != "pve" {
		t.Errorf("addresses: %+v", r.Found)
	}
}
