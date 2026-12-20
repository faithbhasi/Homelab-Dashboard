package jobs

import (
	"strings"
	"testing"
)

func TestRedactRemovesSecrets(t *testing.T) {
	for _, in := range []string{
		"password=hunter2 next", "PASSWORD: hunter2", `sudo -S password "hunter2"`, "--password hunter2", "--token=hunter2",
		"Authorization: Bearer hunter2", "curl https://admin:hunter2@host/x", "api_key = hunter2",
		"-----BEGIN OPENSSH PRIVATE KEY-----\nhunter2\n-----END OPENSSH PRIVATE KEY-----",
	} {
		if out := Redact(in); strings.Contains(out, "hunter2") {
			t.Errorf("%q still holds the secret: %q", in, out)
		}
	}
	for _, keep := range []string{"Reading package lists... Done", "docker compose up -d", "Installed 3 packages"} {
		if Redact(keep) != keep {
			t.Errorf("%q should not change: %q", keep, Redact(keep))
		}
	}
}
