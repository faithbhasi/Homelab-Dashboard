package store

import (
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

func TestOnceAndMonthlyTasks(t *testing.T) {
	st, err := Open(t.TempDir() + "/x.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	at := time.Now().Add(time.Hour).Truncate(time.Second)
	for _, w := range []jobs.When{{Mode: jobs.ModeAt, At: at}, {Mode: jobs.ModeWindow, MonthDay: 31, Start: "03:00"}} {
		id, err := st.CreateTask(&Task{Name: "x", Kind: "docker", TargetID: 1, Subject: "web", Action: "restart", When: w, Next: w.Next(time.Now())})
		if err != nil {
			t.Fatal(err)
		}
		got, err := st.Task(id)
		if err != nil || got.When.Mode != w.Mode || got.When.MonthDay != w.MonthDay || !got.When.At.Equal(w.At) || !got.Enabled {
			t.Fatalf("%+v came back as %+v, %v", w, got, err)
		}
	}
	// a one-time task that has run leaves the schedule
	ts, _ := st.Tasks()
	j, _ := st.Job(ts[0].ID)
	if j.When.Mode != jobs.ModeAt {
		j, _ = st.Job(ts[1].ID)
	}
	j.State = jobs.Done
	st.SaveJob(j)
	if ts, _ = st.Tasks(); len(ts) != 1 {
		t.Errorf("%d tasks are left, want the monthly one", len(ts))
	}
}
