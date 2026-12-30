package store

import (
	"path/filepath"
	"testing"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

// A page that is still open names things by their number, so a number is used once, also after a restart.
func TestNumbersAreNeverUsedAgain(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	reopen := func() {
		s.Close()
		if s, err = Open(p); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { s.Close() }()
	job := func() (int64, error) {
		j := &jobs.Job{Name: "j", Kind: jobs.KindScript, Action: "run", State: jobs.Armed}
		err := s.SaveJob(j)
		return j.ID, err
	}
	for name, x := range map[string]struct {
		add func() (int64, error)
		del func(int64)
	}{
		"system":  {func() (int64, error) { return s.CreateTarget("a", "linux", nil) }, func(id int64) { s.DeleteTarget(id) }},
		"script":  {func() (int64, error) { return s.SaveScript(0, "a", "true") }, func(id int64) { s.DeleteScript(id) }},
		"job":     {job, func(id int64) { s.DeleteJob(id) }},
		"channel": {func() (int64, error) { return s.CreateChannel("a") }, func(id int64) { s.DeleteChannel(id) }},
		"logo":    {func() (int64, error) { return s.AddLogo("a", "image/png", []byte("a")) }, func(id int64) { s.DeleteLogo(id) }},
	} {
		first, err := x.add()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		x.del(first)
		reopen()
		if second, err := x.add(); err != nil || second <= first {
			t.Errorf("%s: number %d was given again as %d (%v)", name, first, second, err)
		}
	}
}
