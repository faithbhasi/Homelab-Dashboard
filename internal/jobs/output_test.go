package jobs

import (
	"strings"
	"testing"
)

type countLog struct {
	Store
	lines []string
}

func (c *countLog) AddLog(_ int64, _, line string) error { c.lines = append(c.lines, line); return nil }

func TestOutputKeepsTheEndOfAVeryLongText(t *testing.T) {
	c := &countLog{}
	NewLog(c, 1).Output(strings.Repeat("x\n", 50000) + "the end\n")
	if len(c.lines) > 2001 || c.lines[len(c.lines)-1] != "the end" {
		t.Fatalf("%d lines, last %q", len(c.lines), c.lines[len(c.lines)-1])
	}
}
