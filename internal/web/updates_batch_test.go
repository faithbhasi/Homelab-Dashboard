package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

// runningBatch confirms an update of the operating system and one container, and holds the first of them.
func runningBatch(t *testing.T) (e *whenEnv, loc string, form url.Values, release func()) {
	e = newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	tid := itoa(e.id)
	hold := make(chan struct{})
	e.reply = func(cmd string) string {
		if strings.Contains(cmd, "'pull'") {
			<-hold
		}
		if strings.Contains(cmd, "tail -n") {
			return "== start\n== done\n"
		}
		if strings.Contains(cmd, "list-timers") {
			js, _ := e.h.st.JobsOf(e.id)
			for _, j := range js {
				if id := j.P("job_id"); id != "" {
					return "updmon-" + id + ".timer"
				}
			}
		}
		return ""
	}
	c, _, loc := e.h.post("/systems/apply", url.Values{"csrf": {e.tok}, "op": {"update"}, "sel": {tid, tid + ":c:web"}})
	if c != 303 {
		t.Fatalf("preview: %d", c)
	}
	loc, _, _ = strings.Cut(loc, "?")
	form = url.Values{"csrf": {e.tok}, "when": {"now"}, "ssh_user_" + tid: {"faith"}, "ssh_password_" + tid: {"pw"}, "confirm_warn": {"1"}}
	if c, body, _ := e.h.post(loc+"/run", form); c != 303 {
		t.Fatalf("run: %d %.2000s", c, body[strings.Index(body, "updbody"):])
	}
	for i := 0; e.h.srv.Sched.Engine.Current() == 0; i++ {
		if i > 400 {
			t.Fatal("nothing started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return e, loc, form, func() { close(hold) }
}

func batchDone(t *testing.T, e *whenEnv, loc string) map[jobs.Kind]*jobs.Job {
	batch := strings.TrimPrefix(loc, "/updates/")
	out := map[jobs.Kind]*jobs.Job{}
	for i := 0; i < 1000; i++ {
		js, _ := e.h.st.JobsInBatch(batch)
		open := false
		for _, j := range js {
			out[j.Kind] = j
			open = open || !j.State.Terminal()
		}
		if !open {
			return out
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the update never ended")
	return nil
}

func TestSecondPressOfUpdateNowChangesNothing(t *testing.T) {
	e, loc, form, release := runningBatch(t)
	// the page shows the progress of all of them, not the form again
	_, body, _ := e.h.get(loc)
	if strings.Contains(body, "doarm") || strings.Count(body, "data-stream=") != 2 || !strings.Contains(body, ">waiting<") {
		t.Errorf("the update page must show the progress while the rest waits: streams=%d", strings.Count(body, "data-stream="))
	}
	e.h.post(loc+"/run", form)                           // a second press
	e.h.post(loc+"/cancel", url.Values{"csrf": {e.tok}}) // the dialog of another tab is closed
	release()
	for k, j := range batchDone(t, e, loc) {
		if j.State != jobs.Done {
			t.Errorf("%s: %s %q", k, j.State, j.LastMsg)
		}
	}
}

func TestCancellingOneWaitingJobLeavesTheOthers(t *testing.T) {
	e, loc, _, release := runningBatch(t)
	js, _ := e.h.st.JobsInBatch(strings.TrimPrefix(loc, "/updates/"))
	var os *jobs.Job
	for _, j := range js {
		if j.Kind == jobs.KindOS {
			os = j
		}
	}
	if c, _, _ := e.h.post("/jobs/"+itoa(os.ID)+"/cancel", url.Values{"csrf": {e.tok}}); c != 303 {
		t.Fatalf("cancel: %d", c)
	}
	release()
	got := batchDone(t, e, loc)
	if got[jobs.KindOS].State != jobs.Cancelled || got[jobs.KindContainer].State != jobs.Done {
		t.Fatalf("os %s, container %s", got[jobs.KindOS].State, got[jobs.KindContainer].State)
	}
}

func TestAnUpdateArmedForLaterIsCancelledFromSchedules(t *testing.T) {
	e := newWhenEnv(t, "manual", map[string]string{"patch_addr": "10.0.0.7", "patch_host_key": updHostKey})
	tid := itoa(e.id)
	loc := e.preview(t, nil)
	at := time.Now().Add(3 * time.Hour).Format("2006-01-02T15:04")
	if c, _, _ := e.h.post(loc+"/run", url.Values{"csrf": {e.tok}, "when": {"at"}, "at": {at}, "ssh_user_" + tid: {"faith"}, "ssh_password_" + tid: {"pw"}, "confirm_warn": {"1"}}); c != 303 {
		t.Fatalf("arm: %d", c)
	}
	js, _ := e.h.st.ActiveJobs()
	if len(js) != 1 || js[0].Kind != jobs.KindOS {
		t.Fatalf("%+v", js)
	}
	id := itoa(js[0].ID)
	// nothing is on the machine yet, so no login is asked for
	if _, body, _ := e.h.get("/automation?view=schedules"); strings.Contains(body, "/jobs/"+id+"/cancel-timer") || !strings.Contains(body, "/jobs/"+id+"/cancel\"") {
		t.Error("Schedules must offer a plain Cancel")
	}
	if c, _, _ := e.h.post("/jobs/"+id+"/cancel-timer", url.Values{"csrf": {e.tok}, "user": {"root"}, "password": {"pw"}}); c != 303 { // a page opened before
		t.Errorf("cancel the timer: %d", c)
	}
	if j, _ := e.h.st.Job(js[0].ID); j.State != jobs.Cancelled {
		t.Errorf("state %s", j.State)
	}
}
