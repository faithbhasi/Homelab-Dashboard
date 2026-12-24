package runner

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

type stateEnv struct {
	*Runner
	id   int64
	now  []checks.Resource
	err  error
	told []string
}

func newStateEnv(t *testing.T) *stateEnv {
	dir := t.TempDir()
	st, err := store.Open(dir + "/u.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, _, err := secrets.OpenBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	e := &stateEnv{Runner: New(st, box), now: []checks.Resource{ctr("web", "running"), ctr("db", "running")}}
	e.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		return checks.Result{Checked: time.Now(), Resources: e.now, Err: e.err}
	}
	e.id, _ = st.CreateTarget("Docker VM", "docker", map[string]string{"url": "http://x"})
	st.CreateChannel("Phone")
	for _, k := range []string{"started", "stopped", "crashed", "down"} {
		st.SetSetting(AlertKey(k), "1")
	}
	st.OnAudit = func(a store.AuditRow) {
		if a.Action != "scan" {
			e.told = append(e.told, a.Action+" "+a.Detail)
		}
	}
	e.ScanAll(context.Background(), "test")
	return e
}

func ctr(name, status string) checks.Resource {
	return checks.Resource{Name: name, Type: "container", Status: status}
}

// poll reads the live state once and returns what was told about it.
func (e *stateEnv) poll(now ...checks.Resource) []string {
	e.now, e.told = now, nil
	e.LiveAll(context.Background())
	return e.told
}

func same(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("told %q, want %q", got, want)
	}
}

func TestStoppedStartedAndFailedAppsAreToldOnce(t *testing.T) {
	e := newStateEnv(t)
	same(t, e.told) // the first reading is only what is there
	same(t, e.poll(ctr("web", "exited"), ctr("db", "running")), "state-stopped web on Docker VM")
	same(t, e.poll(ctr("web", "exited"), ctr("db", "running")))
	same(t, e.poll(ctr("web", "running"), ctr("db", "running")), "state-started web on Docker VM")
	bad := ctr("db", "exited")
	bad.Failed = "exited with code 1"
	same(t, e.poll(ctr("web", "running"), bad), "state-crashed db on Docker VM: exited with code 1")
	same(t, e.poll(ctr("web", "running"), ctr("db", "running"))) // a crash loop also runs now and then
	same(t, e.poll(ctr("web", "running"), bad))
	same(t, e.poll(ctr("web", "running"), ctr("db", "running")))
	same(t, e.poll(ctr("db", "running")), "state-started db on Docker VM", "state-stopped web on Docker VM") // removed is stopped too
	same(t, e.poll(ctr("db", "unknown")))
	same(t, e.poll(ctr("db", "running")))
}

func TestAnUpdateDoesNotTellThatItsAppStopped(t *testing.T) {
	e := newStateEnv(t)
	j := &jobs.Job{Name: "u", Label: "u", Kind: jobs.KindContainer, Action: "update", Subject: "web", TargetID: e.id, State: jobs.Running}
	if err := e.Store.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	same(t, e.poll(ctr("web", "exited"), ctr("db", "running")))
	j.State = jobs.Done
	e.Store.SaveJob(j)
	same(t, e.poll(ctr("web", "running"), ctr("db", "running")))
}

func TestASystemThatStopsAnsweringIsToldAfterTwoTries(t *testing.T) {
	e := newStateEnv(t)
	e.err = errors.New("connection refused")
	same(t, e.poll(e.now...))
	same(t, e.poll(e.now...), "state-down Docker VM: connection refused")
	same(t, e.poll(e.now...))
	e.err = nil
	same(t, e.poll(e.now...), "state-up Docker VM")
}

func TestStateIsReadOnlyWhenSomebodyWantsIt(t *testing.T) {
	e := newStateEnv(t)
	if !e.liveWanted() {
		t.Fatal("a ticked state alert keeps the live poll going")
	}
	for _, k := range []string{"started", "stopped", "crashed", "down"} {
		e.Store.SetSetting(AlertKey(k), "0")
	}
	if e.liveWanted() {
		t.Fatal("nobody wants it")
	}
	same(t, e.poll(ctr("web", "exited"), ctr("db", "running")))
	e.Store.SetSetting(AlertKey("stopped"), "1")
	same(t, e.poll(ctr("web", "exited"), ctr("db", "running"))) // what happened before it was ticked is old news
}

func TestUpdatesAndFailedChecksCanBeUnticked(t *testing.T) {
	e := newStateEnv(t)
	sent := 0
	e.Send = func(context.Context, string, string) error { sent++; return nil }
	pending := []string{"web: 1 -> 2"}
	e.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		return checks.Result{Checked: time.Now(), Pending: pending, Err: e.err}
	}
	e.Store.SetSetting(AlertKey("updates"), "0")
	e.ScanAll(context.Background(), "test")
	e.Store.SetSetting(AlertKey("updates"), "1")
	pending = append(pending, "db: 1 -> 2")
	e.ScanAll(context.Background(), "test")
	if sent != 1 {
		t.Fatalf("%d messages about updates, want 1", sent)
	}
	e.Store.SetSetting(AlertKey("checkfail"), "0")
	e.err = errors.New("no")
	e.ScanAll(context.Background(), "test")
	if sent != 1 {
		t.Fatal("a failed check was told although it is unticked")
	}
}
