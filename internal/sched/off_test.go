package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

// An update runs "compose up", so it would start what the owner switched off.
func TestNothingUpdatesAnAppThatIsOff(t *testing.T) {
	u := foundEnv(t, Window{Containers: true})
	u.st.SetContainerPolicy(u.tid, "web", jobs.PolicyAuto)
	on, off := u.ctrs, []map[string]any{composeCtr("exited", "Exited (0) 2 hours ago", "sha256:"+strings.Repeat("a", 64))}
	js := u.found(t, false, webPending)
	if len(js) != 1 {
		t.Fatal("not armed")
	}
	u.ctrs = off // stopped between the check and the update
	u.s.Tick(context.Background())
	if j, _ := u.st.Job(js[0].ID); j.State != jobs.Skipped || len(u.cmds) != 0 {
		t.Fatalf("%s %q %v", j.State, j.LastMsg, u.cmds)
	}
	u.ctrs = on
	if js = u.found(t, false, webPending); len(js) != 1 {
		t.Fatal("started again, so the update counts again")
	}

	w := scheduledEnv(t)
	w.st.SetContainerPolicy(w.tid, "web", jobs.PolicyAuto)
	w.ctrs = off
	tg := w.setWindow(t, Window{On: true, Days: 0x7f, Start: "03:00", Late: 10, Containers: true})
	if err := w.s.SyncWindow(context.Background(), tg, "faith"); err != nil {
		t.Fatal(err)
	}
	if js, _ := w.st.ActiveJobs(); len(js) != 0 {
		t.Fatal("the weekly window took an app that is off")
	}
}
