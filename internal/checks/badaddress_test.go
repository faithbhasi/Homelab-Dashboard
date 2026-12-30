package checks

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// A mistyped address is a failed check with a reason. It used to end the whole program.
func TestAMistypedAddressIsAnError(t *testing.T) {
	ctx, c := context.Background(), &http.Client{Timeout: time.Second}
	id := "0000000000000000000000000000000000000000000000000000000000000000"
	for _, u := range []string{"http://192.0.2.1:80a", "http://192.0.2.1 :8123", "http://[::1", "http://a%zz", "://", "http://192.0.2.1\x7f"} {
		for name, f := range map[string]func() error{
			"docker":          func() error { _, err := DockerContainers(ctx, c, u); return err },
			"docker found":    func() error { _, err := DockerFound(ctx, c, u, "192.0.2.1"); return err },
			"docker control":  func() error { return DockerControl(ctx, c, u, id, "start") },
			"proxmox":         func() error { return ProxmoxCheck(ctx, c, u, "pve1", "t", "s").Err },
			"proxmox guests":  func() error { _, err := ProxmoxGuests(ctx, c, u, "t", "s"); return err },
			"proxmox figures": func() error { _, err := ProxmoxResources(ctx, c, u, "t", "s"); return err },
			"proxmox power": func() error {
				return ProxmoxControl(ctx, c, u, Guest{Node: "pve1", Type: "qemu", VMID: 1}, "start", "t", "s")
			},
			"proxmox backup":   func() error { _, err := ProxmoxLastBackup(ctx, c, u, "pve1", 1, "t", "s"); return err },
			"proxmox snapshot": func() error { return ProxmoxSnapshot(ctx, c, u, "pve1", "qemu", 1, "x", "t", "s") },
		} {
			func() {
				defer func() {
					if p := recover(); p != nil {
						t.Errorf("%s crashed on %q: %v", name, u, p)
					}
				}()
				if f() == nil {
					t.Errorf("%s: no error for %q", name, u)
				}
			}()
		}
	}
}
