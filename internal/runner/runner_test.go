package runner

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

type sent struct{ title, body string }

func setup(t *testing.T) (*Runner, *[]sent, map[string]checks.Result) {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, _, _ := secrets.OpenBox(t.TempDir())
	r := New(st, box)
	var out []sent
	r.Send = func(_ context.Context, title, body string) error { out = append(out, sent{title, body}); return nil }
	results := map[string]checks.Result{}
	r.Check = func(_ context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
		res := results[cfg["name"]]
		res.Checked = time.Now()
		if string(secret) != "s3cret" && kind == "needs-secret" {
			res.Err = errors.New("secret was not passed through")
		}
		return res
	}
	return r, &out, results
}

func addTarget(t *testing.T, r *Runner, name, kind string) int64 {
	id, err := r.Store.CreateTarget(name, kind, map[string]string{"name": name})
	if err != nil {
		t.Fatal(err)
	}
	t_, _ := r.Store.Target(id)
	r.Store.SetTargetSecret(id, r.Box.Seal([]byte("s3cret"), t_.AAD()))
	return id
}

func TestFirstScanIsBaselineThenOnlyNewItemsAlert(t *testing.T) {
	r, out, res := setup(t)
	addTarget(t, r, "homelab", "needs-secret")
	res["homelab"] = checks.Result{Pending: []string{"libc6 1 -> 2", "curl 7 -> 8"}}

	sum, err := r.ScanAll(context.Background(), "test")
	if err != nil || sum.Pending != 2 || sum.Alerted || len(*out) != 0 {
		t.Fatalf("first scan must not flood: %+v %v", sum, *out)
	}
	sum, _ = r.ScanAll(context.Background(), "test")
	if len(*out) != 0 {
		t.Fatal("nothing new, nothing sent")
	}
	res["homelab"] = checks.Result{Pending: []string{"libc6 1 -> 2", "curl 7 -> 8", "openssl 3 -> 4"}}
	sum, _ = r.ScanAll(context.Background(), "test")
	if !sum.Alerted || sum.NewItems != 1 || len(*out) != 1 || !strings.Contains((*out)[0].body, "openssl 3 -> 4") || strings.Contains((*out)[0].body, "libc6") {
		t.Fatalf("only the new item is alerted: %+v %+v", sum, *out)
	}
}

func TestFailureAlertsOnceNotEveryNight(t *testing.T) {
	r, out, res := setup(t)
	addTarget(t, r, "truenas", "needs-secret")
	res["truenas"] = checks.Result{} // healthy baseline
	r.ScanAll(context.Background(), "t")
	res["truenas"] = checks.Result{Err: errors.New("ENONET no network")}
	r.ScanAll(context.Background(), "t")
	if len(*out) != 1 || !strings.Contains((*out)[0].title, "1 checks failed") {
		t.Fatalf("%+v", *out)
	}
	r.ScanAll(context.Background(), "t")
	if len(*out) != 1 {
		t.Fatal("a persisting failure must not alert nightly")
	}
	res["truenas"] = checks.Result{}
	r.ScanAll(context.Background(), "t")
	res["truenas"] = checks.Result{Err: errors.New("again")}
	r.ScanAll(context.Background(), "t")
	if len(*out) != 2 {
		t.Fatal("a new failure after recovery alerts again")
	}
}

func TestSecretIsDecryptedPassedAndTamperingIsAFailure(t *testing.T) {
	r, _, res := setup(t)
	id := addTarget(t, r, "x", "needs-secret")
	res["x"] = checks.Result{}
	r.ScanAll(context.Background(), "t")
	if rr, _ := r.Store.Results(); !rr[id].OK {
		t.Fatalf("secret did not reach the checker: %q", rr[id].Err)
	}
	r.Store.SetTargetSecret(id, "bogus")
	r.ScanAll(context.Background(), "t")
	if rr, _ := r.Store.Results(); rr[id].OK || !strings.Contains(rr[id].Err, "malformed") {
		t.Fatalf("%+v", rr[id])
	}
}

func TestWeeklyModeHoldsBackThenSendsEverything(t *testing.T) {
	r, out, res := setup(t)
	addTarget(t, r, "h", "k")
	res["h"] = checks.Result{Pending: []string{"a 1 -> 2"}}
	r.ScanAll(context.Background(), "t") // baseline
	r.Store.SetSetting("alert_mode", "weekly")
	r.Store.SetSetting("weekly_day", time.Now().AddDate(0, 0, 1).Weekday().String()) // not today
	res["h"] = checks.Result{Pending: []string{"a 1 -> 2", "b 1 -> 2"}}
	r.ScanAll(context.Background(), "t")
	if len(*out) != 0 {
		t.Fatal("weekly mode holds new items back until the weekly day")
	}
	r.Store.SetSetting("weekly_day", time.Now().Weekday().String())
	r.ScanAll(context.Background(), "t")
	if len(*out) != 1 || !strings.Contains((*out)[0].title, "weekly: 2 updates waiting") {
		t.Fatalf("%+v", *out)
	}
	r.ScanAll(context.Background(), "t")
	if len(*out) != 1 {
		t.Fatal("once per week")
	}
}

func TestConcurrentScanRefused(t *testing.T) {
	r, _, res := setup(t)
	addTarget(t, r, "h", "k")
	res["h"] = checks.Result{}
	block, started := make(chan struct{}), make(chan struct{})
	r.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		close(started)
		<-block
		return checks.Result{Checked: time.Now()}
	}
	done := make(chan struct{})
	go func() { r.ScanAll(context.Background(), "a"); close(done) }()
	<-started
	if _, err := r.ScanAll(context.Background(), "b"); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	close(block)
	<-done
}

func TestNextRun(t *testing.T) {
	loc := time.FixedZone("x", 0)
	now := time.Date(2026, 12, 6, 10, 30, 0, 0, loc)
	if n := NextRun(now, "00:00"); !n.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, loc)) {
		t.Fatal(n)
	}
	if n := NextRun(now, "23:15"); !n.Equal(time.Date(2026, 12, 6, 23, 15, 0, 0, loc)) {
		t.Fatal(n)
	}
	if n := NextRun(now, "garbage"); !n.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, loc)) {
		t.Fatal("bad setting falls back to midnight:", n)
	}
}

func TestWithPortAndTruenasURL(t *testing.T) {
	for in, want := range map[string]string{"10.0.3.40": "10.0.3.40:22", "10.0.3.40:2222": "10.0.3.40:2222", "host.lan": "host.lan:22", "fd00::1": "[fd00::1]:22"} {
		if got := withPort(in, "22"); got != want {
			t.Errorf("%s -> %s want %s", in, got, want)
		}
	}
	for in, want := range map[string]string{"10.0.3.10": "wss://10.0.3.10", "https://nas.lan/": "wss://nas.lan", "wss://nas.lan": "wss://nas.lan"} {
		if got := truenasURL(in); got != want {
			t.Errorf("%s -> %s want %s", in, got, want)
		}
	}
}

func TestUndeliveredAlertsAreRetried(t *testing.T) {
	r, _, res := setup(t)
	addTarget(t, r, "homelab", "needs-secret")
	res["homelab"] = checks.Result{Pending: []string{"libc6 1 -> 2"}}
	r.ScanAll(context.Background(), "t") // baseline

	var delivered []string
	down := true
	r.Send = func(_ context.Context, title, body string) error {
		if down {
			return errors.New("ntfy unreachable")
		}
		delivered = append(delivered, body)
		return nil
	}
	res["homelab"] = checks.Result{Pending: []string{"libc6 1 -> 2", "curl 7 -> 8"}}
	if sum, _ := r.ScanAll(context.Background(), "t"); sum.Alerted {
		t.Fatal("delivery was down")
	}
	down = false
	if sum, _ := r.ScanAll(context.Background(), "t"); !sum.Alerted || len(delivered) != 1 || !strings.Contains(delivered[0], "curl 7 -> 8") {
		t.Fatalf("the update must be alerted once delivery works again: %+v %q", sum, delivered)
	}
	if r.ScanAll(context.Background(), "t"); len(delivered) != 1 {
		t.Fatal("and then only once")
	}
}

func TestUndeliveredFailureAlertIsRetried(t *testing.T) {
	r, _, res := setup(t)
	addTarget(t, r, "homelab", "needs-secret")
	res["homelab"] = checks.Result{}
	r.ScanAll(context.Background(), "t")

	var delivered []string
	down := true
	r.Send = func(_ context.Context, title, body string) error {
		if down {
			return errors.New("down")
		}
		delivered = append(delivered, body)
		return nil
	}
	res["homelab"] = checks.Result{Err: errors.New("403 forbidden")}
	r.ScanAll(context.Background(), "t") // fails, alert undeliverable
	down = false
	r.ScanAll(context.Background(), "t")
	if len(delivered) != 1 || !strings.Contains(delivered[0], "403 forbidden") {
		t.Fatalf("failure alert lost: %q", delivered)
	}
	r.ScanAll(context.Background(), "t")
	if len(delivered) != 1 {
		t.Fatal("failure alerted again once delivered")
	}
}

func TestUndeliveredWeeklyDigestIsNotMarkedSent(t *testing.T) {
	r, _, res := setup(t)
	addTarget(t, r, "homelab", "needs-secret")
	r.Store.SetSetting("alert_mode", "weekly")
	r.Store.SetSetting("weekly_day", time.Now().Weekday().String())
	res["homelab"] = checks.Result{Pending: []string{"libc6 1 -> 2"}}
	r.Send = func(context.Context, string, string) error { return errors.New("down") }
	r.ScanAll(context.Background(), "t")
	if r.Store.Setting("last_weekly", "") != "" {
		t.Fatal("a weekly digest that was never delivered was recorded as sent")
	}
	var got int
	r.Send = func(context.Context, string, string) error { got++; return nil }
	r.ScanAll(context.Background(), "t")
	if got != 1 {
		t.Fatalf("digest should go out on the next scan, got %d", got)
	}
}

func TestPanicInACheckBecomesAFailure(t *testing.T) {
	r, _, _ := setup(t)
	addTarget(t, r, "homelab", "needs-secret")
	r.Check = func(context.Context, string, map[string]string, []byte) checks.Result { panic("index out of range") }
	sum, err := r.ScanAll(context.Background(), "t")
	if err != nil || sum.Failed != 1 {
		t.Fatalf("a panicking check must be reported as a failed check: %+v %v", sum, err)
	}
}

// A system whose first check failed (wrong password, say) has no baseline yet: when it starts
// working, what is pending then is the baseline, not a flood of "new" updates.
func TestFirstGoodScanAfterAFailedOneIsStillTheBaseline(t *testing.T) {
	r, out, res := setup(t)
	addTarget(t, r, "homelab", "needs-secret")
	res["homelab"] = checks.Result{Err: errors.New("401 wrong password")}
	r.ScanAll(context.Background(), "test")
	*out = nil
	res["homelab"] = checks.Result{Pending: []string{"libc6 1 -> 2", "curl 7 -> 8"}}
	if sum, _ := r.ScanAll(context.Background(), "test"); sum.Alerted || len(*out) != 0 {
		t.Fatalf("the first good scan must be silent: %+v %+v", sum, *out)
	}
	res["homelab"] = checks.Result{Pending: []string{"libc6 1 -> 2", "curl 7 -> 8", "openssl 3 -> 4"}}
	if sum, _ := r.ScanAll(context.Background(), "test"); !sum.Alerted || len(*out) != 1 {
		t.Fatalf("a genuinely new item after the baseline must alert: %+v %+v", sum, *out)
	}
}

// If part of a check could not run (one registry down), the items it would have shown are not
// gone. They must not be announced as new when the check works again.
func TestPartialResultDoesNotCauseRepeatAlerts(t *testing.T) {
	r, out, res := setup(t)
	addTarget(t, r, "homelab", "needs-secret")
	res["homelab"] = checks.Result{Pending: []string{"a: 1 -> 2", "b: 1 -> 2"}}
	r.ScanAll(context.Background(), "test") // baseline
	res["homelab"] = checks.Result{Pending: []string{"a: 1 -> 2"}, Partial: true}
	r.ScanAll(context.Background(), "test")
	res["homelab"] = checks.Result{Pending: []string{"a: 1 -> 2", "b: 1 -> 2"}}
	r.ScanAll(context.Background(), "test")
	if len(*out) != 0 {
		t.Fatalf("b was announced again after a flaky scan: %+v", *out)
	}
}

// StartScanAll must claim the scan before it returns, so a page read right after the Scan button
// always sees it running (it used to start a goroutine and sleep 150 ms).
func TestStartScanClaimsBeforeReturning(t *testing.T) {
	r, _, _ := setup(t)
	addTarget(t, r, "h", "k")
	block := make(chan struct{})
	r.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		<-block
		return checks.Result{Checked: time.Now()}
	}
	if !r.StartScanAll("a") {
		t.Fatal("the first scan must start")
	}
	if !r.Running() {
		t.Fatal("Running() must be true as soon as StartScanAll returns")
	}
	if r.StartScanAll("b") {
		t.Fatal("a second scan must be refused while one runs")
	}
	close(block)
	for i := 0; i < 200 && r.Running(); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if r.Running() {
		t.Fatal("the scan must finish")
	}
}

func TestAlertLinksOpenTheExactUpdateDialog(t *testing.T) {
	r, out, res := setup(t)
	id := addTarget(t, r, "vm", "docker")
	res["vm"] = checks.Result{Pending: []string{"web: newer image behind x/web:latest"}}
	r.ScanAll(context.Background(), "test") // baseline
	r.Store.SetSetting("external_url", "https://lh.example/")
	res["vm"] = checks.Result{Pending: []string{"web: newer image behind x/web:latest", "db: newer image behind x/db:1", "needs a space: no"}}
	r.ScanAll(context.Background(), "test")
	if len(*out) != 1 {
		t.Fatalf("alerts: %v", *out)
	}
	body := (*out)[0].body
	want := "https://lh.example/updates/start?sel=" + strconv.FormatInt(id, 10) + "%3Ac%3Adb"
	if !strings.Contains(body, want) || strings.Contains(body, "%3Ac%3Aneeds") {
		t.Errorf("body:\n%s", body)
	}
	r.Store.SetSetting("external_url", "")
	if got := r.Link(id, "docker", []string{"web: x"}, false); got != "" {
		t.Errorf("without an external URL there is no link: %q", got)
	}
	r.Store.SetSetting("external_url", "https://lh.example")
	if got, sid := r.Link(id, "docker", []string{"web: x", "docker-ce 5:1 -> 5:2"}, false), strconv.FormatInt(id, 10); got != "https://lh.example/updates/start?sel="+sid+"%3Ac%3Aweb&sel="+sid {
		t.Errorf("a container and its machine: %q", got)
	}
	if got := r.Link(id, "linux", []string{"libc6 1 -> 2"}, false); got != "https://lh.example/updates/start?sel="+strconv.FormatInt(id, 10) {
		t.Errorf("a host links to its own update: %q", got)
	}
}

func TestQueuedScanIsNeverDroppedAndShowsAsRunning(t *testing.T) {
	r, _, _ := setup(t)
	id := addTarget(t, r, "h", "k")
	block := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	r.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		mu.Lock()
		calls++
		mu.Unlock()
		<-block
		return checks.Result{Checked: time.Now()}
	}
	if !r.StartScanAll("a") {
		t.Fatal("the first scan must start")
	}
	r.QueueScanOne("b", id) // arrives while a scan runs: must wait, not vanish
	close(block)
	for i := 0; i < 300 && r.Running(); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if r.Running() || calls != 2 {
		t.Fatalf("both scans must run to the end: running=%v checks=%d", r.Running(), calls)
	}
}

// A queued baseline for a system that is deleted before it runs (and whose id is then reused) must not run.
func TestQueuedScanOfADeletedSystemDoesNotTouchTheNewOne(t *testing.T) {
	r, _, _ := setup(t)
	id := addTarget(t, r, "gone", "k")
	block := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	r.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		mu.Lock()
		calls++
		mu.Unlock()
		<-block
		return checks.Result{Checked: time.Now()}
	}
	if !r.StartScanAll("a") {
		t.Fatal("scan must start")
	}
	for i := 0; i < 300; i++ { // the first scan is inside its check before anything is deleted
		mu.Lock()
		n := calls
		mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.QueueScanOne("b", id)
	if err := r.Store.DeleteTarget(id); err != nil {
		t.Fatal(err)
	}
	if id2, _ := r.Store.CreateTarget("new", "k", map[string]string{}); id2 != id {
		t.Skip("the database did not reuse the id")
	}
	close(block)
	for i := 0; i < 300 && r.Running(); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if r.Running() || calls != 1 {
		t.Fatalf("the stale queued scan must be skipped and release the scan flag: running=%v checks=%d", r.Running(), calls)
	}
}

func TestEveryCheckIsRecordedWithEachSystem(t *testing.T) {
	r, _, results := setup(t)
	add := func(n string) int64 {
		id, err := r.Store.CreateTarget(n, "docker", map[string]string{"name": n})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	add("a")
	add("b")
	results["a"] = checks.Result{Pending: []string{"x", "y"}}
	results["b"] = checks.Result{Err: errors.New("timed out, token=abc123secret")}
	last := func() store.AuditRow {
		rows, _ := r.Store.AuditList(1)
		return rows[0]
	}
	r.ScanAll(context.Background(), "admin")
	a := last()
	if a.Actor != "admin" || a.Check == nil || len(a.Check.Systems) != 2 {
		t.Fatalf("%+v", a)
	}
	if s := a.Check.Systems; s[0].Name != "a" || s[0].Found != 2 || s[1].Err == "" || strings.Contains(s[1].Err, "abc123secret") {
		t.Fatalf("%+v", s)
	}

	// refused, because one is running
	r.claim()
	if r.StartScanAll("admin") {
		t.Fatal("started twice")
	}
	if a := last(); a.Check == nil || a.Check.State != "skipped" {
		t.Fatalf("a refused check must be recorded: %+v", a)
	}
	r.mu.Lock()
	r.running = false
	r.mu.Unlock()

	// stopped halfway: the rest is listed as not reached
	ctx, cancel := context.WithCancel(context.Background())
	r.After = func(context.Context, *store.Target, checks.Result) { cancel() }
	r.ScanAll(ctx, "schedule")
	if a := last(); a.Check.State != "stopped" || len(a.Check.Systems) != 2 || a.Check.Systems[1].State != "skipped" {
		t.Fatalf("%+v", a.Check)
	}

	// Lighthouse went away in the middle of one
	r.Store.SetSetting(openCheck, "schedule")
	r.Recover()
	if a := last(); a.Actor != "schedule" || a.Check == nil || a.Check.State != "stopped" {
		t.Fatalf("%+v", a)
	}
	n, _ := r.Store.AuditList(100)
	r.Recover()
	if m, _ := r.Store.AuditList(100); len(m) != len(n) {
		t.Fatal("recorded twice")
	}
}
