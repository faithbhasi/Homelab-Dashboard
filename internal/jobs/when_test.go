package jobs

import (
	"testing"
	"time"
)

func amsterdam(t *testing.T) *time.Location {
	t.Helper()
	l, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		t.Skip("no time zone data here")
	}
	return l
}

func TestMonthlyRunsOnTheLastDayOfAShorterMonth(t *testing.T) {
	w := When{Mode: ModeWindow, MonthDay: 31, Start: "03:00"}
	if err := w.Validate(); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, at := range w.Upcoming(time.Date(2027, 1, 31, 3, 0, 0, 0, time.UTC), 4) {
		got = append(got, at.Format("2006-01-02 15:04"))
	}
	want := []string{"2027-02-28 03:00", "2027-03-31 03:00", "2027-04-30 03:00", "2027-05-31 03:00"}
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if next := (When{Mode: ModeWindow, MonthDay: 29, Start: "03:00"}).Next(time.Date(2028, 2, 1, 0, 0, 0, 0, time.UTC)); next.Day() != 29 || next.Month() != 2 {
		t.Errorf("day 29 in a leap year: %v", next)
	}
	if next := (When{Mode: ModeWindow, MonthDay: 1, Start: "03:00"}).Next(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)); next.Format("2006-01-02") != "2027-01-01" {
		t.Errorf("over the new year: %v", next)
	}
}

func TestRunsKeepTheirClockTimeWhenTheClocksChange(t *testing.T) {
	l := amsterdam(t)
	for name, w := range map[string]When{"daily": {Mode: ModeWindow, Days: 0x7f, Start: "03:30"}, "weekly": {Mode: ModeWindow, Days: 1, Start: "03:30"}, "monthly": {Mode: ModeWindow, MonthDay: 28, Start: "03:30"}} {
		for _, from := range []time.Time{time.Date(2027, 3, 26, 12, 0, 0, 0, l), time.Date(2027, 10, 29, 12, 0, 0, 0, l)} {
			prev := from
			for _, at := range w.Upcoming(from, 5) {
				if at.Format("15:04") != "03:30" || !at.After(prev) {
					t.Errorf("%s from %v: %v after %v", name, from, at, prev)
				}
				prev = at
			}
		}
	}
	// 02:30 does not exist on 28 March 2027: that night still gets exactly one run
	n := 0
	for _, at := range (When{Mode: ModeWindow, Days: 0x7f, Start: "02:30"}).Upcoming(time.Date(2027, 3, 27, 12, 0, 0, 0, l), 3) {
		if at.Format("01-02") == "03-28" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the night the clocks go forward has %d runs, want 1", n)
	}
}

func TestTimingInWords(t *testing.T) {
	at := time.Date(2026, 12, 27, 3, 0, 0, 0, time.UTC)
	for want, w := range map[string]When{
		"now":                                {Mode: ModeNow},
		"on Sun 27 Dec 2026 at 03:00":        {Mode: ModeAt, At: at},
		"every day at 03:00":                 {Mode: ModeWindow, Days: 0x7f, Start: "03:00"},
		"every Sunday at 03:00":              {Mode: ModeWindow, Days: 1, Start: "03:00"},
		"every Monday and Thursday at 03:00": {Mode: ModeWindow, Days: 0b10010, Start: "03:00"},
		"on day 5 of every month at 03:00":   {Mode: ModeWindow, MonthDay: 5, Start: "03:00"},
		"on day 31 of every month, or its last day, at 03:00": {Mode: ModeWindow, MonthDay: 31, Start: "03:00"},
	} {
		if got := w.Text(); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if (When{Mode: ModeWindow, MonthDay: 32, Start: "03:00"}).Validate() == nil || (When{Mode: ModeWindow, Start: "03:00"}).Validate() == nil {
		t.Error("day 32 or no day at all must be refused")
	}
}
