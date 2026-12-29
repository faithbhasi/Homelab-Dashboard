package web

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Every date of the past year is in exactly one group, whatever today is: a Monday, the 1st of a month, 1 January,
// the days around a clock change, a leap day.
func TestAuditGroupsHoldEveryDateOnce(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	for _, start := range []string{"2026-12-23", "2026-12-21", "2026-12-01", "2027-01-01", "2026-03-29", "2026-10-25", "2028-02-29", "2026-03-31", "2027-02-28"} {
		today, _ := time.ParseInLocation("2006-01-02", start, zone)
		for _, clock := range []time.Duration{time.Minute, 23*time.Hour + 58*time.Minute} {
			now := today.Add(clock)
			gs := auditGroups(now, store.AuditDays)
			seen := map[string]bool{}
			for _, g := range gs {
				if seen[g.Label] {
					t.Errorf("%s: two groups called %q", start, g.Label)
				}
				seen[g.Label] = true
			}
			for i := 0; i <= store.AuditDays; i++ {
				noon := time.Date(now.Year(), now.Month(), now.Day()-i, 12, 0, 0, 0, zone)
				in := 0
				for _, g := range gs {
					if !noon.Before(g.From) && noon.Before(g.To) {
						in++
					}
				}
				if in != 1 {
					t.Fatalf("%s: %s is in %d groups", start, noon.Format("2006-01-02"), in)
				}
			}
		}
	}
}

func TestAuditGroupNames(t *testing.T) {
	label := func(now, day string) string {
		n, _ := time.ParseInLocation("2006-01-02", now, time.Local)
		d, _ := time.ParseInLocation("2006-01-02", day, time.Local)
		for _, g := range auditGroups(n.Add(9*time.Hour), store.AuditDays) {
			if !d.Before(g.From) && d.Before(g.To) {
				return g.Label
			}
		}
		return ""
	}
	for _, c := range [][3]string{
		{"2026-12-23", "2026-12-17", "Last 7 days"}, {"2026-12-23", "2026-12-16", "Last week"}, {"2026-12-23", "2026-12-13", "2 weeks ago"}, {"2026-12-23", "2026-12-01", "3 weeks ago"}, {"2026-12-23", "2026-11-29", "Last month"}, {"2026-12-23", "2026-10-31", "2 months ago"},
		{"2026-12-21", "2026-12-14", "Last week"}, {"2026-12-21", "2026-12-15", "Last 7 days"}, // a Monday
		{"2027-01-01", "2026-12-25", "Last week"}, {"2027-01-01", "2026-12-24", "Last week"}, {"2027-01-01", "2026-12-06", "Last month"}, {"2027-01-01", "2026-11-30", "2 months ago"}, // across the year
	} {
		if got := label(c[0], c[1]); got != c[2] {
			t.Errorf("on %s, %s is under %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

// A check by hand, a scheduled one and a failed one each show who started it and every system's result.
func TestAuditShowsWhatEachCheckFound(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	h.st.CreateTarget("nas", "truenas", map[string]string{"host": "10.0.0.2"})
	fail := errors.New("no route to host, password=hunter2")
	var res checks.Result
	h.srv.Runner.Check = checkStub(func() checks.Result { return res })
	day := "/settings/audit?from=" + time.Now().Format("2006-01-02") + "&to=" + time.Now().Format("2006-01-02")

	res = checks.Result{Checked: time.Now(), Pending: []string{"a", "b"}}
	h.srv.Runner.ScanAll(t.Context(), "admin")
	_, page, _ := h.get(day)
	has(t, page, "admin", "Checked 1 system", "nas", "2 updates")

	res = checks.Result{Checked: time.Now(), Err: fail}
	h.srv.Runner.ScanAll(t.Context(), "schedule")
	_, page, _ = h.get(day + "&f=failed")
	has(t, page, "On schedule", "1 failed", "no route to host")
	if strings.Contains(page, "hunter2") {
		t.Error("a password reached the audit log")
	}
	if strings.Contains(page, ">scan<") {
		t.Error("a code name shows")
	}
	_, page, _ = h.get(day + "&f=signins")
	if strings.Contains(page, "Checked 1 system") {
		t.Error("the filter is ignored")
	}
}

func TestAuditFoldsQuietScheduledChecks(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	h.st.CreateTarget("nas", "truenas", map[string]string{"host": "10.0.0.2"})
	h.srv.Runner.Check = checkStub(func() checks.Result { return checks.Result{Checked: time.Now()} })
	for range 24 {
		h.srv.Runner.ScanAll(t.Context(), "schedule")
	}
	today := time.Now().Format("2006-01-02")
	_, page, _ := h.get("/settings/audit?from=" + today + "&to=" + today)
	has(t, page, "Checked 24 times, nothing new", "Each time")
	if strings.Contains(page, "Checked 1 system") {
		t.Error("the quiet checks must be one line")
	}
	_, page, _ = h.get("/settings/audit")
	has(t, page, "Last 7 days", "Today", "24 checks")
}

// More than a year of rows does not hide anything: the oldest day kept can still be opened.
func TestAuditReachesTheWholeYear(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	old := time.Now().AddDate(0, 0, -300)
	h.st.AuditAt(old, "admin", "settings", "the old one")
	for range 400 {
		h.st.Audit("admin", "settings", "newer")
	}
	_, page, _ := h.get("/settings/audit")
	if strings.Contains(page, "the old one") {
		t.Error("closed groups must not carry their entries")
	}
	has(t, page, "months ago")
	d := old.Format("2006-01-02")
	_, page, _ = h.get("/settings/audit?from=" + d + "&to=" + d)
	has(t, page, "the old one", "Changed the settings")
}

// Every action name in the code has words; a new one without them would show its code name.
func TestEveryAuditActionHasPlainWords(t *testing.T) {
	for _, a := range auditActionsInCode(t) {
		if got, _, _ := auditWords(a); got == sentence(strings.ReplaceAll(a, "-", " ")) {
			t.Errorf("%q has no plain words: %q", a, got)
		}
	}
}

func checkStub(f func() checks.Result) func(context.Context, string, map[string]string, []byte) checks.Result {
	return func(context.Context, string, map[string]string, []byte) checks.Result { return f() }
}

// auditActionsInCode reads the action names passed to Audit from the source.
func auditActionsInCode(t *testing.T) (out []string) {
	t.Helper()
	re := regexp.MustCompile(`Audit\([^\n]*?, "([a-z]+(?:-[a-z]+)*)"`)
	for _, dir := range []string{".", "../jobs", "../sched", "../runner"} {
		fs, _ := filepath.Glob(dir + "/*.go")
		for _, f := range fs {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, _ := os.ReadFile(f)
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				out = append(out, m[1])
			}
		}
	}
	if len(out) < 50 {
		t.Fatalf("only %d actions found", len(out))
	}
	return out
}
