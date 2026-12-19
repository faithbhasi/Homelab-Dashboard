package web

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/faithbhasi/homelab-dashboard/internal/runner"
)

// parseEvery turns "30" + "minutes" or "2" + "hours" into minutes. Empty means 0: not set.
func parseEvery(n, unit string) (int, error) {
	n = strings.TrimSpace(n)
	if n == "" {
		return 0, nil
	}
	v, err := strconv.Atoi(n)
	if err != nil || v < 1 {
		return 0, errors.New("enter a whole number")
	}
	switch unit {
	case "hours":
		v *= 60
	case "minutes":
	default:
		return 0, errors.New("pick minutes or hours")
	}
	if v < runner.MinEvery || v > runner.MaxEvery {
		return 0, fmt.Errorf("use between %d minutes and 7 days", runner.MinEvery)
	}
	return v, nil
}

func orDefault(err error, def string) string {
	if err != nil {
		return err.Error() + "."
	}
	return def
}

// splitEvery shows stored minutes as the largest whole unit: 90 is 90 minutes, 120 is 2 hours.
func splitEvery(stored string) (on bool, n int, unit string) {
	m, _ := strconv.Atoi(stored)
	if m < runner.MinEvery {
		return false, 30, "minutes"
	}
	if m%60 == 0 {
		return true, m / 60, "hours"
	}
	return true, m, "minutes"
}

// everyLabel is how a tile says when it refreshes.
func everyLabel(m int, scanTime string) string {
	switch {
	case m < runner.MinEvery:
		return "daily at " + scanTime
	case m%60 == 0 && m == 60:
		return "every hour"
	case m%60 == 0:
		return fmt.Sprintf("every %d hours", m/60)
	}
	return fmt.Sprintf("every %d minutes", m)
}
