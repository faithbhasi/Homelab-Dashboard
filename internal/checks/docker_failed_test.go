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

func TestHowLongAContainerIsUp(t *testing.T) {
	const min, hour, day = 60, 3600, 86400
	for status, want := range map[string]int64{"Up Less than a second": 1, "Up 40 seconds": 40, "Up About a minute": min, "Up 5 minutes (healthy)": 5 * min, "Up About an hour": hour,
		"Up 47 hours": 47 * hour, "Up 3 days (unhealthy)": 3 * day, "Up 5 weeks": 35 * day, "Up 4 months": 120 * day, "Up 2 years": 730 * day,
		"Exited (0) 3 days ago": 0, "Restarting (1) 5 seconds ago": 0, "Created": 0, "": 0, "Up": 0} {
		if got := containerResource(dockerContainer{Status: status}, nil, 0).Uptime; got != want {
			t.Errorf("%q: %d, want %d", status, got, want)
		}
	}
}
