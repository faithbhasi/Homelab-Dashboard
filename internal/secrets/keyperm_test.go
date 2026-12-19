package secrets

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLooseKeyFileIsWarnedAbout(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := OpenBox(dir); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	if _, _, err := OpenBox(dir); err != nil || out.Len() != 0 {
		t.Fatalf("a 0600 key must not warn: %v %q", err, out.String())
	}
	os.Chmod(filepath.Join(dir, "master.key"), 0o644)
	if _, _, err := OpenBox(dir); err != nil || !strings.Contains(out.String(), "chmod 600") {
		t.Fatalf("a world-readable key must warn: %v %q", err, out.String())
	}
}
