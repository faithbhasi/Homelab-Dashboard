package runner

import (
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

func TestEveryFor(t *testing.T) {
	own := &store.Target{Config: map[string]string{"poll_every": "15"}}
	none := &store.Target{Config: map[string]string{}}
	bad := &store.Target{Config: map[string]string{"poll_every": "1"}}
	for _, c := range []struct {
		t      *store.Target
		global string
		want   time.Duration
	}{{own, "120", 15 * time.Minute}, {none, "120", 2 * time.Hour}, {none, "0", 0}, {bad, "60", time.Hour}, {none, "99999", 0}} {
		if got := EveryFor(c.t, c.global); got != c.want {
			t.Errorf("%v/%s: %v want %v", c.t.Config, c.global, got, c.want)
		}
	}
}
