package auth

import (
	"fmt"
	"testing"
	"time"
)

func TestLimiterMemoryIsBounded(t *testing.T) {
	l := NewLimiter(5, time.Minute, time.Minute)
	for i := 0; i < 3*maxTracked; i++ {
		l.Fail(fmt.Sprintf("made-up-user-%d", i))
	}
	if len(l.failures) > maxTracked {
		t.Fatalf("tracking %d keys, cap is %d", len(l.failures), maxTracked)
	}
	// a locked-out key survives the churn
	for i := 0; i < 5; i++ {
		l.Fail("victim")
	}
	for i := 0; i < 2*maxTracked; i++ {
		l.Fail(fmt.Sprintf("more-%d", i))
	}
	if l.Allow("victim") == nil {
		t.Fatal("a locked account was forgotten under load")
	}
}
