package web

import "strconv"

type optLabel struct{ Secs, Label string }

// keepOpts are the choices for how long usage history is kept (the value is days).
var keepOpts = []optLabel{{"1", "1 day"}, {"7", "7 days"}, {"30", "30 days"}}

func keepOK(v string) bool { return v == "1" || v == "7" || v == "30" }

// liveOpts are the choices for how often usage is refreshed. A value saved by an older version that is
// not one of the presets stays selectable as it is.
func liveOpts(cur string) []optLabel {
	o := []optLabel{{"0", "Off"}, {"60", "Every minute"}, {"180", "Every 3 minutes"}, {"300", "Every 5 minutes"}, {"900", "Every 15 minutes"}}
	for _, x := range o {
		if x.Secs == cur {
			return o
		}
	}
	if n, err := strconv.Atoi(cur); err == nil && n > 0 {
		o = append(o, optLabel{cur, "Every " + cur + " seconds (as set before)"})
	}
	return o
}
