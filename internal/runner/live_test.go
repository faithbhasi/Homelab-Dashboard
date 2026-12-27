package runner

import (
	"context"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

func TestLiveEveryDefaultsAndMinimum(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/u.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r := &Runner{Store: st}
	if r.LiveEvery() != time.Minute {
		t.Errorf("default %v", r.LiveEvery())
	}
	for in, want := range map[string]time.Duration{"30": 30 * time.Second, "5": 15 * time.Second, "0": time.Minute, "x": time.Minute} {
		st.SetSetting("live_every", in)
		if got := r.LiveEvery(); got != want {
			t.Errorf("live_every %q: %v want %v", in, got, want)
		}
	}
}

// A live poll updates state and usage and the live time, and leaves the pending list and the update
// check time alone. It runs with the live flag so the check makes no registry lookups.
func TestLivePollKeepsThePendingList(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir + "/u.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	box, _, err := secrets.OpenBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := New(st, box)
	live, state := false, "exited"
	r.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		if checks.Live(ctx) {
			live = true
			return checks.Result{Checked: time.Now(), Resources: []checks.Resource{{Name: "web", Type: "container", Status: state}}}
		}
		return checks.Result{Checked: time.Now().Add(-time.Hour), Pending: []string{"web: 1 -> 2"}, Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running", DiskUsed: 7}}}
	}
	id, _ := st.CreateTarget("D", "docker", map[string]string{"url": "http://x"})
	r.ScanAll(context.Background(), "test")
	before, _ := st.Results()
	if !r.LiveAll(context.Background()) || !live {
		t.Fatal("no live poll ran")
	}
	after, _ := st.Results()
	a, b := after[id], before[id]
	if len(a.Pending) != 0 || !a.Checked.Equal(b.Checked) {
		t.Errorf("an update does not count while the container is off: %v %v", a.Pending, a.Checked)
	}
	if a.Resources[0].DiskUsed != 7 {
		t.Error("the size from the last check must stay: a live poll does not read it")
	}
	if a.Resources[0].Status != "exited" || a.LiveChecked.Before(a.Checked) || time.Since(a.LiveChecked) > time.Minute {
		t.Errorf("live status not saved: %+v live=%v", a.Resources, a.LiveChecked)
	}
	if time.Since(r.LiveLast()) > time.Minute {
		t.Error("LiveLast not set")
	}
	state = "running"
	r.LiveAll(context.Background())
	if again, _ := st.Results(); len(again[id].Pending) != 1 {
		t.Error("the update must count again once the container runs")
	}
}
