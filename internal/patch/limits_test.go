package patch

import (
	"strings"
	"testing"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

func TestOutputOfAMachineIsLimited(t *testing.T) {
	var b checks.Buf
	b.Write([]byte("first\n"))
	part := []byte(strings.Repeat("x", 1<<20))
	for range 20 {
		if n, err := b.Write(part); n != len(part) || err != nil {
			t.Fatal("the rest must be read and dropped, or the command would hang or fail")
		}
	}
	if s := b.String(); len(s) > 5<<20 || !strings.HasPrefix(s, "first\n") || !strings.Contains(s, "cut off") {
		t.Fatalf("%d bytes kept", len(s))
	}
}
