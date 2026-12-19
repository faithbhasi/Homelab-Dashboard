package hapush

import (
	"testing"
	"time"
)

func TestApprovalCannotBeCollectedLongAfterItExpired(t *testing.T) {
	now := time.Now()
	s := &Service{cfg: Config{Expiry: 60 * time.Second}, m: map[string]*challenge{}, now: func() time.Time { return now }}
	s.m["x"] = &challenge{number: "42", state: "approved", expires: now.Add(60 * time.Second)}
	now = now.Add(70 * time.Second) // a little late: still fine
	if st := s.Poll(nil, "x"); st != "approved" {
		t.Fatalf("a prompt answered in time and collected a moment later: %s", st)
	}
	s.m["y"] = &challenge{number: "42", state: "approved", expires: now.Add(-5 * time.Minute)}
	if st := s.Poll(nil, "y"); st != "expired" {
		t.Fatalf("an approval left for minutes must not log anyone in: %s", st)
	}
}
