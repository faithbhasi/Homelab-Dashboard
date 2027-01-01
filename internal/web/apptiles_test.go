package web

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/store"
)

func TestTilesAreCalledAfterTheAppNotItsServerContainer(t *testing.T) {
	for _, c := range [][3]string{{"immich_server", "immich", "immich"}, {"paperless-webserver-1", "paperless", "paperless"}, {"docs-web", "stack", "docs-web"},
		{"immich_machine_learning", "immich", "immich_machine_learning"}, {"lighthouse", "lighthouse", "lighthouse"}, {"web", "", "web"}} {
		it := store.Item{Kind: "container", Project: c[1], Key: c[0], Detected: store.ItemInfo{Name: c[0]}}
		if got := tileName(it); got != c[2] {
			t.Errorf("%s of %s: %q, want %q", c[0], c[1], got, c[2])
		}
	}
	if got := tileName(store.Item{Kind: "container", Project: "immich", Detected: store.ItemInfo{Name: "immich_server"}, Edited: map[string]string{"name": "Photos"}}); got != "Photos" {
		t.Errorf("the owner's own name: %q", got)
	}
}

// The tile of a page that only others can reach follows its container: asking the page would always show red.
func TestAPageLighthouseCannotReachGetsATileWithoutAPageCheck(t *testing.T) {
	h := newHarness(t)
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://192.0.2.1:2375"})
	h.st.SyncItems(id, []checks.Found{{Kind: "container", Key: "immich_server", Name: "immich_server", Project: "immich", Links: []string{"http://192.0.2.9"}},
		{Kind: "container", Key: "dns", Name: "dns", Links: []string{"http://192.0.2.20"}}}, true)
	its, _ := h.st.Items(id)
	for _, i := range its {
		h.st.SetItemURL(i.ID, i.Detected.Links[0], i.Key != "dns")
	}
	h.srv.makeTiles(id, false)
	look := func(when string) {
		t.Helper()
		apps := h.srv.loadApps()
		if len(apps) != 2 || apps[0].Name != "dns" || apps[0].Check || apps[1].Name != "immich" || !apps[1].Check {
			t.Errorf("%s: %+v", when, apps)
		}
	}
	look("new")
	h.srv.saveApps(h.srv.loadApps())
	look("saved again")
	if it, _ := h.st.Item(its[len(its)-1].ID); len(it.Edited) != 0 {
		t.Errorf("saving the list is not an edit: %v", it.Edited)
	}
}

// "Was there an update last week, and did one fail?" is answered by name, time and reason.
func TestUpdateHistoryListsWhatWasUpdatedAndWhatFailed(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	if _, b, _ := h.get("/"); !strings.Contains(between(b, "wg-history", "</article>"), "No updates yet") {
		t.Error("an empty history says so")
	}
	id, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://192.0.2.1:2375"})
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	h.st.AuditAt(ago(7*24*time.Hour), "x", "job-done", "Scheduled update of container plex on VM: done")
	h.st.AuditAt(ago(6*24*time.Hour), "x", "job-failed", "Update container web on VM: pull failed: no space left")
	h.st.AuditAt(ago(5*24*time.Hour), "x", "job-rolled-back", "Automatic update of container web on VM")
	h.st.AuditAt(ago(4*24*time.Hour), "x", "job-done", "Update the operating system of VM: done")
	h.st.AuditAt(ago(3*24*time.Hour), "x", "job-done", "Restart container plex on VM: done")
	h.st.AuditAt(ago(30*time.Minute), "x", "job-done", "Update container dns on VM: done")
	h.st.AddHistory(ago(8*24*time.Hour).Format("2006-01-02"), id, checks.Result{Err: errors.New("down")})
	two := func(v string) []checks.Found {
		return []checks.Found{{Kind: "container", Key: "byhand", Name: "byhand", Version: v}, {Kind: "container", Key: "dns", Name: "dns", Version: v}}
	}
	h.st.SyncItems(id, two("1"), true)
	h.st.SyncItems(id, two("2"), true) // both are new: one by hand, and dns from Lighthouse a moment ago
	var got []string
	for _, e := range h.srv.updateHistory() {
		got = append(got, e.Class+" "+e.Name+" "+e.Text)
	}
	want := []string{"ok byhand updated outside Lighthouse", "ok dns updated", "ok VM updated", "warn web update failed, and the previous version was put back",
		"bad web update failed: pull failed: no space left", "ok plex updated", "bad VM could not be checked"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s", strings.Join(got, "\n"))
	}
	_, b, _ := h.get("/")
	has(t, between(b, "wg-history", "</article>"), `class="ugraph"`, "no space left", ago(7*24*time.Hour).Format("Mon 2 Jan, 15:04"), "/settings/audit")
}

// One bar per day: how many updates there were, and how each of them ended.
func TestUpdateGraphCountsEachAppOnceByHowItsDayEnded(t *testing.T) {
	at := func(d, h int) time.Time {
		n := time.Now()
		return time.Date(n.Year(), n.Month(), n.Day()-d, h, 0, 0, 0, time.Local)
	}
	ev := func(d, h int, key, class string) event { return event{At: at(d, h), Key: key, Class: class} }
	days := updateDays([]event{ // newest first
		ev(1, 20, "web@VM", "ok"), ev(1, 19, "web@VM", "bad"), ev(1, 18, "web@NAS", "ok"), ev(1, 17, "db@VM", "warn"), ev(1, 0, "", "bad"), ev(40, 1, "old@VM", "ok"),
	}, map[string]int{at(1, 0).Format("2006-01-02"): 3, at(0, 0).Format("2006-01-02"): 9}, 2)
	if len(days) != graphDays {
		t.Fatalf("%d days", len(days))
	}
	y, now, before := days[graphDays-2], days[graphDays-1], days[graphDays-3]
	if y.Total != 3 || len(y.Segs) != 2 || y.Segs[0].Class != "bad" || y.Segs[0].N != 1 || y.Segs[1].Class != "ok" || y.Segs[1].N != 2 {
		t.Errorf("yesterday: %+v", y)
	}
	if want := "3 updates: 2 updated, 1 failed. 3 were waiting at the end of the day"; y.Text != want {
		t.Errorf("got %q, want %q", y.Text, want)
	}
	if now.Total != 2 || len(now.Segs) != 1 || now.Segs[0].Class != "warn" || now.Text != "2 waiting now" {
		t.Errorf("today: %+v", now)
	}
	if before.Total != 0 || before.Text != "No updates" {
		t.Errorf("a quiet day: %+v", before)
	}
	sum := 0
	for _, d := range days {
		h := 0
		for _, g := range d.Segs {
			h += g.H
		}
		sum += d.Total
		if h > graphMax {
			t.Errorf("a bar of %d pixels", h)
		}
	}
	if sum != 5 {
		t.Errorf("%d updates in all: what is older, or is no update, does not count", sum)
	}
}

// Pressing Update changes the colours of today's bar, not its height: what failed is still waiting, and counts once.
func TestTodaysTotalStaysWhileUpdatesRun(t *testing.T) {
	now := time.Now()
	bad, ok := event{At: now, Key: "web@VM", Class: "bad"}, event{At: now, Key: "db@VM", Class: "ok"}
	for _, c := range []struct {
		evs     []event
		waiting int
		text    string
	}{{nil, 3, "3 waiting now"}, {[]event{ok}, 2, "1 update, all went through. 2 waiting now"}, {[]event{bad, ok}, 2, "2 updates: 1 updated, 1 failed. 2 waiting now"}} {
		if d := updateDays(c.evs, nil, c.waiting)[graphDays-1]; d.Total != 3 || d.Text != c.text {
			t.Errorf("%d waiting: total %d, %q", c.waiting, d.Total, d.Text)
		}
	}
}
