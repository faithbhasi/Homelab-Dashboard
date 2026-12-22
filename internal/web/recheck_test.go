package web

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
	"golang.org/x/crypto/ssh"
)

// The waits are short for every test, and set before any test starts so that a re-check left running
// by an earlier test never races with a later one.
func init() { rescanWait, recheckAgain = 10*time.Millisecond, 30*time.Millisecond }

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func doneJob(t *testing.T, h *harness, tid int64, name string) *jobs.Job {
	j := &jobs.Job{Name: "Update " + name, Kind: jobs.KindContainer, TargetID: tid, Action: "update", Subject: name, Label: "Update container " + name + " on Docker VM",
		State: jobs.Done, LastOK: true, LastMsg: "done", When: jobs.When{Mode: jobs.ModeNow}, Params: map[string]string{}}
	if err := h.st.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	return j
}

// recheckHarness has a Docker system with two containers pending. check decides what the next scan finds.
type recheckHarness struct {
	*harness
	id    int64
	mu    sync.Mutex
	res   checks.Result
	gate  chan struct{} // when set, a scan waits for it
	fresh []bool
}

func newRecheck(t *testing.T) *recheckHarness {
	r := &recheckHarness{harness: newHarness(t)}
	r.signedIn()
	r.id, _ = r.st.CreateTarget("Docker VM", "docker", map[string]string{"url": "http://10.0.0.1:2375"})
	r.res = checks.Result{Pending: []string{"web: 1.27 -> 1.28", "api: 1.0 -> 1.1"}}
	r.srv.Runner.Check = func(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		r.mu.Lock()
		g, res := r.gate, r.res
		r.fresh = append(r.fresh, checks.Fresh(ctx))
		r.mu.Unlock()
		if g != nil {
			<-g
		}
		res.Checked = time.Now()
		return res
	}
	r.srv.Runner.ScanAll(context.Background(), "test")
	r.mu.Lock()
	r.fresh = nil
	r.mu.Unlock()
	t.Cleanup(func() { waitFor(t, "re-checks to finish", func() bool { return !r.srv.rescanPending() }) })
	return r
}

func (r *recheckHarness) set(res checks.Result) { r.mu.Lock(); r.res = res; r.mu.Unlock() }

func metas(body string) int { return strings.Count(body, `http-equiv="refresh"`) }

// After a job ends, every page shows the new count without a reload by hand, and while the re-check is
// pending they say so and keep reloading, with one meta refresh tag.
func TestAfterAJobEveryPageShowsTheNewCount(t *testing.T) {
	r := newRecheck(t)
	r.st.SetSetting("app_links", "")
	pages := []string{"/", "/automation?view=updates", "/systems"}
	for _, p := range pages {
		if _, b, _ := r.get(p); !strings.Contains(b, "2 updates") && !strings.Contains(b, `pill updates">2<`) && !strings.Contains(b, "2 waiting") {
			t.Logf("setup: %s does not show the pending count in a form this test knows: %.0f", p, 0.0)
		}
	}
	gate := make(chan struct{})
	r.mu.Lock()
	r.gate = gate
	r.mu.Unlock()
	r.set(checks.Result{}) // the update installed everything
	j := doneJob(t, r.harness, r.id, "web")
	r.srv.Sched.Engine.After(*j)
	if !r.srv.rescanPending() || !r.srv.Checking(r.id) {
		t.Fatal("the re-check must be pending the moment the job ends, before the scan starts")
	}
	for _, p := range pages {
		_, b, _ := r.get(p)
		if !strings.Contains(b, "Checking") {
			t.Errorf("%s must say Checking… while the system is re-checked", p)
		}
		if metas(b) != 1 {
			t.Errorf("%s: %d meta refresh tags while checking, want exactly one", p, metas(b))
		}
	}
	close(gate)
	waitFor(t, "the re-check", func() bool { return !r.srv.rescanPending() })
	for _, p := range pages {
		_, b, _ := r.get(p)
		if strings.Contains(b, "Checking") || strings.Contains(b, `pill updates">2<`) || strings.Contains(b, "2 updates") {
			t.Errorf("%s still shows the old count after the re-check", p)
		}
		if metas(b) > 1 {
			t.Errorf("%s: %d meta refresh tags", p, metas(b))
		}
	}
	rs, _ := r.st.Results()
	if len(rs[r.id].Pending) != 0 {
		t.Fatal("the stored result is the one every page reads")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.fresh) == 0 || !r.fresh[0] {
		t.Errorf("the re-check must bypass cached registry data: %v", r.fresh)
	}
}

func TestRecheckAgainAMinuteLater(t *testing.T) {
	r := newRecheck(t)
	r.set(checks.Result{})
	r.mu.Lock()
	r.fresh = nil
	r.mu.Unlock()
	r.srv.Sched.Engine.After(*doneJob(t, r.harness, r.id, "web"))
	waitFor(t, "two re-checks", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.fresh) >= 2 && !r.srv.rescanPending() })
}

func TestStillPendingSaysWhy(t *testing.T) {
	cases := []struct {
		name string
		res  checks.Result
		want string
	}{
		{"tag unchanged", checks.Result{Pending: []string{"web: 1.27 -> 1.28"}}, "tag is unchanged"},
		{"digest differs", checks.Result{Pending: []string{"web: newer image behind nginx:latest"}}, "digest still differs"},
		{"not recreated", checks.Result{Pending: []string{"web: newer image behind nginx:latest"}, Notes: []string{"web: runs an image that is no longer tagged. A newer image was probably pulled but the container was not recreated"}}, "not recreated"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRecheck(t)
			r.set(c.res)
			j := doneJob(t, r.harness, r.id, "web")
			r.srv.Sched.Engine.After(*j)
			waitFor(t, "the re-check", func() bool { return !r.srv.rescanPending() })
			got, _ := r.st.Job(j.ID)
			if !strings.HasPrefix(got.LastMsg, "updated, still pending: ") || !strings.Contains(got.LastMsg, c.want) {
				t.Fatalf("job says %q, want still pending: %s", got.LastMsg, c.want)
			}
		})
	}
}

func TestStillPendingOSReasons(t *testing.T) {
	r := newRecheck(t)
	h := r.harness
	lid, _ := h.st.CreateTarget("Box", "linux", map[string]string{"addr": "10.0.0.9"})
	for _, c := range []struct {
		res  checks.Result
		want string
	}{
		{checks.Result{Pending: []string{"libc6 2.1 -> 2.2"}}, "held back"},
		{checks.Result{Pending: []string{"linux-image 6.1 -> 6.2"}, Notes: []string{"reboot required"}}, "reboot is needed"},
	} {
		r.set(c.res)
		j := &jobs.Job{Name: "OS update on Box", Kind: jobs.KindOS, TargetID: lid, Action: "update", Label: "Update the operating system of Box", State: jobs.Done, LastOK: true, LastMsg: "done", When: jobs.When{Mode: jobs.ModeNow}}
		h.st.SaveJob(j)
		h.srv.Sched.Engine.After(*j)
		waitFor(t, "the re-check", func() bool { return !h.srv.rescanPending() })
		got, _ := h.st.Job(j.ID)
		if !strings.Contains(got.LastMsg, "updated, still pending") || !strings.Contains(got.LastMsg, c.want) {
			t.Errorf("job says %q, want %q", got.LastMsg, c.want)
		}
	}
}

func TestFailedRecheckSaysWhy(t *testing.T) {
	r := newRecheck(t)
	r.set(checks.Result{Err: errors.New("connection refused")})
	j := doneJob(t, r.harness, r.id, "web")
	r.srv.Sched.Engine.After(*j)
	waitFor(t, "the re-check", func() bool { return !r.srv.rescanPending() })
	got, _ := r.st.Job(j.ID)
	if !strings.Contains(got.LastMsg, "could not re-check after the update: connection refused") {
		t.Fatalf("job says %q", got.LastMsg)
	}
}

// The typed login is gone from memory by the time anything can read the job as Done.
func TestLoginWipedBeforeJobIsDone(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	id, _ := h.st.CreateTarget("Docker VM", "docker", map[string]string{"url": "http://10.0.0.1:2375"})
	h.srv.Sched.Engine.Register(jobs.KindScript, okExec{})
	j := &jobs.Job{Name: "x", Kind: jobs.KindScript, TargetID: id, Action: "run", Label: "x", State: jobs.Preview, Trust: jobs.TrustManual, When: jobs.When{Mode: jobs.ModeNow}, Params: map[string]string{}}
	if err := h.st.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	h.srv.Vault.Put(sched.JobKey(j.ID), []byte("typed-login"), time.Hour)
	var bad, seen atomic.Bool
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if x, err := h.st.Job(j.ID); err == nil && x.State == jobs.Done {
				if h.srv.Vault.Has(sched.JobKey(j.ID)) {
					bad.Store(true)
				}
				seen.Store(true)
				return
			}
		}
	}()
	if err := h.srv.Sched.Engine.Run(context.Background(), j.ID, "test"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the job to read Done", seen.Load)
	close(stop)
	wg.Wait()
	if bad.Load() {
		t.Fatal("the job read Done while the typed login was still in memory")
	}
	waitFor(t, "re-check", func() bool { return !h.srv.rescanPending() })
}

type okExec struct{}

func (okExec) Precheck(context.Context, *jobs.Job, *jobs.Log) error { return nil }
func (okExec) Execute(context.Context, *jobs.Job, *jobs.Log) error  { return nil }
func (okExec) Verify(context.Context, *jobs.Job, *jobs.Log) error   { return nil }
func (okExec) Rollback(context.Context, *jobs.Job, *jobs.Log) error { return jobs.ErrNoRollback }

func TestOneMetaRefreshTag(t *testing.T) {
	h := newHarness(t)
	data := map[string]any{"Refresh": true, "RefreshSlow": true, "RefreshN": 30}
	h.srv.setRefresh("dashboard", data)
	if data["Meta"] != 3 {
		t.Fatalf("the shortest interval wins, got %v", data["Meta"])
	}
	data = map[string]any{"RefreshSlow": true, "RefreshN": 30}
	h.srv.setRefresh("dashboard", data)
	if data["Meta"] != 30 {
		t.Fatalf("got %v", data["Meta"])
	}
}

// A change made from a page (a container or VM power action) re-checks that one system.
func TestAfterChangeRechecksThatSystem(t *testing.T) {
	r := newRecheck(t)
	r.mu.Lock()
	r.fresh = nil
	r.mu.Unlock()
	r.srv.afterChange(r.id, "after container start")
	if !r.srv.Checking(r.id) {
		t.Fatal("pending must be set at once")
	}
	waitFor(t, "the re-check", func() bool { return !r.srv.rescanPending() })
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.fresh) != 1 {
		t.Fatalf("scans: %d, want one", len(r.fresh))
	}
}

// The operating system row offers an update only when one may be pending: a Docker host is not
// read, so it counts as current for a while after Lighthouse's own OS update finished.
func TestOSButtonHiddenWhenCurrent(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	id, _ := h.st.CreateTarget("Docker-VM", "docker", map[string]string{"url": "http://10.0.0.1:2375"})
	_, body, _ := h.get("/automation?view=scripts")
	if !strings.Contains(body, "Update the operating system") {
		t.Fatal("an unchecked Docker host should offer the OS update")
	}
	h.srv.markOSUpdated(id)
	_, body, _ = h.get("/automation?view=scripts")
	if strings.Contains(body, "Update the operating system") || !strings.Contains(body, "up to date since the update") {
		t.Fatalf("after the update the button should be gone and the row say it is up to date")
	}
	h.st.SetSetting(osUpdatedKey(id), time.Now().Add(-osUpdatedTTL-time.Hour).Format(time.RFC3339))
	if _, body, _ = h.get("/automation?view=scripts"); !strings.Contains(body, "Update the operating system") {
		t.Fatal("the button should come back once the old result is too old to trust")
	}
}

type aptExec struct{ out *string }

func (a aptExec) Root(ctx context.Context, cmd string) (string, error) {
	if strings.Contains(cmd, "reboot-required") {
		return "", errors.New("exit 1")
	}
	return *a.out, nil
}
func (aptExec) Close() error { return nil }

// With a stored SSH login a scan reads a Docker host's packages, and the OS row shows what it found.
func TestDockerHostOSPendingFromStoredLogin(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	const hostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dkTrHzmpK"
	id, _ := h.st.CreateTarget("Docker-VM", "docker", map[string]string{"url": "http://10.0.0.1:2375", "patch_addr": "10.0.0.9", "patch_host_key": hostKey})
	tg, _ := h.st.Target(id)
	out := "Listing...\nlibc6/stable 2.2 amd64 [upgradable from: 2.1]\n"
	h.srv.Sched.Dial = func(ctx context.Context, addr string, hk ssh.PublicKey, c patch.Cred) (patch.Executor, error) {
		return aptExec{&out}, nil
	}
	h.srv.scanDockerOS(context.Background(), tg) // no stored login: nothing is read
	if _, ok := h.srv.osScanOf(id); ok {
		t.Fatal("read a host's packages without a stored login")
	}
	blob, _ := json.Marshal(map[string]any{"U": "admin", "P": []byte("pw")})
	h.st.SetCred(sched.SSHCredKey(id), h.srv.Box.Seal(blob, store.CredAAD(sched.SSHCredKey(id))))
	h.srv.scanDockerOS(context.Background(), tg)
	_, body, _ := h.get("/automation?view=scripts")
	if !strings.Contains(body, "Update the operating system") || strings.Contains(body, "not checked by Lighthouse") {
		t.Fatal("a pending package should show the OS update button with a count")
	}
	out = "Listing...\n"
	h.srv.scanDockerOS(context.Background(), tg)
	_, body, _ = h.get("/automation?view=scripts")
	if strings.Contains(body, "Update the operating system") || !strings.Contains(body, "up to date (read over SSH") {
		t.Fatal("nothing pending should hide the button")
	}
}
