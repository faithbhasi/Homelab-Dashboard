package web

import (
	"context"
	"errors"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
)

// rescanAfter checks a system again once an update job on it has finished, so the Overview shows what is
// still waiting instead of the counts from before the patch. If a scan is already running it waits for it.
func (s *Server) rescanAfter(j jobs.Job) {
	if (j.Kind != jobs.KindOS && j.Kind != jobs.KindContainer) || j.TargetID == 0 {
		return
	}
	for i := 0; i < 20; i++ {
		_, err := s.Runner.ScanOne(context.Background(), "after job: "+j.Label, j.TargetID)
		if !errors.Is(err, runner.ErrBusy) {
			return
		}
		time.Sleep(rescanWait)
	}
}

var rescanWait = 3 * time.Second
