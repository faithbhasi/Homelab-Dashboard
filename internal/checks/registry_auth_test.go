package checks

import "testing"

func TestRegistryHost(t *testing.T) {
	for ref, want := range map[string]string{"nginx": "docker.io", "nginx:1.27": "docker.io", "ghcr.io/foo/bar:latest": "ghcr.io", "lscr.io/linuxserver/x": "lscr.io", "docker.io/library/redis": "docker.io"} {
		if got := RegistryHost(ref); got != want {
			t.Errorf("%s: %q want %q", ref, got, want)
		}
	}
	if RegistryHost("::bad") != "" {
		t.Error("a bad ref has no host")
	}
}
