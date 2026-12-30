package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/updater"
)

// A container inherits the labels of its image. Compose overwrites them, docker run does not, so an image could name a
// compose file of its own, in a folder it can write to, and have it started as root.
func TestAnImageCannotChooseTheComposeFile(t *testing.T) {
	plan := func(image map[string]string) string {
		u := usetup(t, jobs.TrustManual)
		u.image = image
		tg, _ := u.st.Target(u.tid)
		p, err := u.s.PlanContainer(context.Background(), tg, "web")
		if err != nil {
			t.Fatal(err)
		}
		if (p.Manual == "") != (len(p.Commands) > 0) {
			t.Error("a refused container must have no commands")
		}
		return p.Manual
	}
	for _, l := range []string{updater.LabelWorkingDir, updater.LabelConfigs} {
		v := map[string]string{updater.LabelWorkingDir: "/opt/stack", updater.LabelConfigs: "/opt/stack/compose.yml"}[l]
		if m := plan(map[string]string{l: v}); !strings.Contains(m, "image") {
			t.Errorf("%s came from the image: %q", l, m)
		}
	}
	// docker compose build marks the images it makes with project and service
	if m := plan(map[string]string{updater.LabelProject: "stack", updater.LabelService: "web", updater.LabelWorkingDir: "/somewhere/else"}); m != "" {
		t.Errorf("compose set its own folder: %q", m)
	}
}
