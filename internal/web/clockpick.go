package web

import (
	"errors"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// The clock picker is one component used wherever a person sets a time: the Arm popup, schedules and the
// nightly check. The server stays the source of truth. A picker posts plain fields, a date as YYYY-MM-DD
// (name_date) and a time as HH:MM (name_time, or just name for a time of day on its own), exactly what the
// native <input type=date> and <input type=time> that it falls back to post. clockpick.js adds the calendar
// and the clock on top of those two inputs, and nothing depends on it.

// pickData is what the "tpick" template draws.
type pickData struct {
	Name, Kind  string // Kind: time (a time of day) or datetime (a date and a time)
	Date, Time  string // current values
	Label, TZ   string
	Min         string // earliest date (today), YYYY-MM-DD
	Required    bool
	Hour12, ISO bool
}

func zoneName() string {
	if n := time.Local.String(); n != "Local" && n != "" {
		return n
	}
	z, _ := time.Now().Zone()
	return z
}

// timePick is the template function behind {{template "tpick" (timePick "scan_time" .ScanTime "Nightly check time")}}.
func timePick(name, value, label string) pickData {
	return pickData{Name: name, Kind: "time", Time: value, Label: label, TZ: zoneName(), Required: true}
}

// dateTimePick takes the value as the old datetime-local text (2006-01-02T15:04) or empty.
func dateTimePick(name, value, label string) pickData {
	d, t, _ := strings.Cut(value, "T")
	return pickData{Name: name, Kind: "datetime", Date: d, Time: t, Label: label, TZ: zoneName(), Min: time.Now().Format("2006-01-02"), Required: true}
}

var _ = template.HTML("")

var clockRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// formClock reads a time of day (HH:MM).
func formClock(r *http.Request, name string) (string, error) {
	v := strings.TrimSpace(r.FormValue(name))
	if !clockRe.MatchString(v) {
		return "", errors.New("use a time like 03:30")
	}
	return v, nil
}

var (
	errPickPast   = errors.New("that time has already passed")
	errPickNoSuch = errors.New("that time does not exist on that day, because the clocks change then")
	errPickBad    = errors.New("choose a date and a time")
)

// formWhen reads a date and time from a picker: name_date and name_time, or the old single name field
// (2006-01-02T15:04). It is read in the server's time zone. A time that the clocks skip (the hour that goes
// missing when summer time starts) is refused rather than moved, and a time that is not after now is refused.
func formWhen(r *http.Request, name string, now time.Time) (time.Time, error) {
	v := strings.TrimSpace(r.FormValue(name))
	if d, t := strings.TrimSpace(r.FormValue(name+"_date")), strings.TrimSpace(r.FormValue(name+"_time")); d != "" || t != "" {
		v = d + "T" + t
	}
	return wallTime(v, now)
}

// wallTime reads 2006-01-02T15:04 on the server's clock, under the rules above.
func wallTime(v string, now time.Time) (time.Time, error) {
	at, err := time.ParseInLocation("2006-01-02T15:04", v, time.Local)
	if err != nil {
		return time.Time{}, errPickBad
	}
	if at.Format("2006-01-02T15:04") != v { // the wall clock has no such minute: Go would move it forward
		return time.Time{}, errPickNoSuch
	}
	if !at.After(now) {
		return time.Time{}, errPickPast
	}
	return at, nil
}
