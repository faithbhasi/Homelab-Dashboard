package checks

import (
	"errors"
	"testing"
)

func TestLooksLocal(t *testing.T) {
	for _, c := range []struct {
		ref, err string
		want     bool
	}{
		{"meettunes:latest", "digest: UNAUTHORIZED: authentication required", true},
		{"lighthouse:latest", "digest: MANIFEST_UNKNOWN: manifest unknown", true},
		{"ghcr.io/x/app:latest", "digest: NAME_UNKNOWN: repository not found", true},
		{"ghcr.io/x/app:latest", "digest: UNAUTHORIZED: needs login", false},
		{"nginx:latest", "digest: Get: dial tcp: timeout", false},
	} {
		if got := looksLocal(c.ref, errors.New(c.err)); got != c.want {
			t.Errorf("%s %q: got %v", c.ref, c.err, got)
		}
	}
}
