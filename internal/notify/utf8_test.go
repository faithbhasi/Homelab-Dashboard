package notify

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// A character cut in half is invalid UTF-8, and some services refuse the whole message for it.
func TestDigestNeverSplitsACharacter(t *testing.T) {
	long := strings.Repeat("é", 200) // two bytes each
	_, body := Digest([]Item{{System: "a", Kind: "linux", Failed: long}, {System: "b", Kind: "linux", Lines: []string{long, long}}}, false)
	if !utf8.ValidString(body) {
		t.Fatalf("invalid UTF-8 in the alert: %q", body)
	}
	many := make([]Item, 0, 80)
	for i := 0; i < 80; i++ {
		many = append(many, Item{System: strings.Repeat("ü", 30), Kind: "linux", Lines: []string{long}})
	}
	_, body = Digest(many, false)
	if !utf8.ValidString(body) || len(body) > 1510 {
		t.Fatalf("body must be short and valid: %d bytes, valid=%v", len(body), utf8.ValidString(body))
	}
}
