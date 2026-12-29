package web

import (
	"fmt"
	"strings"
	"time"
)

func fmtBytes(n int64) string {
	if n <= 0 {
		return "0"
	}
	const u = 1024.0
	f := float64(n)
	switch {
	case f >= u*u*u*u:
		return fmt.Sprintf("%.2f TB", f/(u*u*u*u))
	case f >= u*u*u:
		return fmt.Sprintf("%.1f GB", f/(u*u*u))
	case f >= u*u:
		return fmt.Sprintf("%.0f MB", f/(u*u))
	}
	return fmt.Sprintf("%.0f KB", f/u)
}

func fmtPct(p float64) string { return fmt.Sprintf("%.0f%%", p) }

func fmtAgo(t time.Time) string {
	if t.IsZero() || t.Unix() <= 0 {
		return "never"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

func fmtUptime(sec int64) string {
	if sec <= 0 {
		return "-"
	}
	switch {
	case sec >= 48*3600:
		return fmt.Sprintf("%d days", sec/86400)
	case sec >= 3600:
		return fmt.Sprintf("%d h", sec/3600)
	case sec >= 60:
		return fmt.Sprintf("%d min", sec/60)
	}
	return "< 1 min"
}

func barWidth(used, max int64) int {
	if max <= 0 {
		return 0
	}
	p := int(float64(used) / float64(max) * 100)
	if p > 100 {
		p = 100
	}
	if p < 0 {
		p = 0
	}
	return p
}

func barClass(used, max int64) string {
	switch p := barWidth(used, max); {
	case p >= 90:
		return "bar-bad"
	case p >= 75:
		return "bar-warn"
	}
	return "bar-ok"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// noun picks the singular or plural word without the number, for places that print the count themselves.
func noun(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// noteTone says whether a note from a check needs attention ("warn") or is only information.
func noteTone(n string) string {
	l := strings.ToLower(n)
	for _, k := range []string{"could not", "unavailable", "no longer tagged", "reboot", "new kernel", "failed", "error"} {
		if strings.Contains(l, k) {
			return "warn"
		}
	}
	return "info"
}

// fmtSince is "12 s ago" down to the second, for the "Updated" lines that must show fresh data is fresh.
func fmtSince(t time.Time) string {
	if t.IsZero() || t.Unix() <= 0 {
		return "never"
	}
	if d := time.Since(t); d < time.Minute {
		if d < 0 {
			d = 0
		}
		return fmt.Sprintf("%d s ago", int(d.Seconds()))
	}
	return fmtAgo(t)
}
