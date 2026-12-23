package store

import (
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

func TestLastPatchedIsDetectedBetweenChecks(t *testing.T) {
	s := open(t)
	tid, _ := s.CreateTarget("VM", "docker", nil)
	sync := func(image string, waiting ...string) (ctr, host Item) {
		c := found("plex", "media")
		c.Version = image
		s.SyncItems(tid, []checks.Found{{Kind: "host", Name: "VM", Waiting: waiting}, c}, true)
		return item(t, s, tid, "plex"), item(t, s, tid, "")
	}
	if c, h := sync("sha256:a", "libssl3 3.0.1", "curl 8.1"); c.Detected.Patched != 0 || h.Detected.Patched != 0 {
		t.Fatal("the first check knows nothing about earlier updates")
	}
	if c, h := sync("sha256:a", "libssl3 3.0.1", "curl 8.1", "vim 9"); c.Detected.Patched != 0 || h.Detected.Patched != 0 {
		t.Fatal("one more waiting update is not a patch")
	}
	c, h := sync("sha256:b", "curl 8.1", "vim 9")
	if c.Detected.Patched < time.Now().Add(-time.Minute).Unix() || c.Detected.PatchedBy == "" {
		t.Errorf("a new image is a patch: %+v", c.Detected)
	}
	if h.Detected.Patched < time.Now().Add(-time.Minute).Unix() {
		t.Errorf("a waiting update that is gone was installed: %+v", h.Detected)
	}
	when := c.Detected.Patched
	if c, _ := sync("sha256:b", "curl 8.1", "vim 9"); c.Detected.Patched != when {
		t.Error("the date stays until the next change")
	}
	// the machine's own package history is better than what the check noticed
	at := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)
	s.SyncItems(tid, []checks.Found{{Kind: "host", Name: "VM", Waiting: []string{"vim 9"}, Patched: at}}, false)
	if h := item(t, s, tid, ""); h.Detected.Patched != at.Unix() || h.Detected.PatchedBy != "from the machine's package history" {
		t.Errorf("history: %+v", h.Detected)
	}
}
