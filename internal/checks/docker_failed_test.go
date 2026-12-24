package checks

import "testing"

func TestWhyAContainerFailed(t *testing.T) {
	for _, c := range []struct{ state, status, want string }{
		{"running", "Up 2 hours", ""}, {"running", "Up 2 hours (unhealthy)", "unhealthy"}, {"running", "Up 2 hours (healthy)", ""},
		{"exited", "Exited (0) 3 minutes ago", ""}, {"exited", "Exited (137) 3 minutes ago", ""}, {"exited", "Exited (1) 3 minutes ago", "exited with code 1"},
		{"restarting", "Restarting (1) 5 seconds ago", "keeps restarting"},
	} {
		if got := ctFailed(dockerContainer{State: c.state, Status: c.status}); got != c.want {
			t.Errorf("%s: %q, want %q", c.status, got, c.want)
		}
	}
}
