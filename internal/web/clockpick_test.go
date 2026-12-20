package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func newFormRequest(v url.Values) *http.Request {
	r := httptest.NewRequest("POST", "/x", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func TestFormWhenReadsTheDateAndTimeFieldsAndTheOldSingleField(t *testing.T) {
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.Local)
	for name, v := range map[string]url.Values{
		"picker fields": {"at_date": {"2026-01-20"}, "at_time": {"03:30"}},
		"old field":     {"at": {"2026-01-20T03:30"}},
	} {
		r := newFormRequest(v)
		got, err := formWhen(r, "at", now)
		if err != nil || got.Format("2006-01-02 15:04") != "2026-01-20 03:30" || got.Location() != time.Local {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
}

func TestFormWhenRefusesThePastAndBadValues(t *testing.T) {
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.Local)
	for _, v := range []url.Values{
		{"at_date": {"2026-01-15"}, "at_time": {"11:59"}}, // earlier today
		{"at_date": {"2026-01-15"}, "at_time": {"12:00"}}, // right now is not in the future
		{"at_date": {"2026-01-15"}},                       // no time
		{"at_date": {"nope"}, "at_time": {"03:30"}},
		{"at_date": {"2026-02-30"}, "at_time": {"03:30"}},
		{},
	} {
		if _, err := formWhen(newFormRequest(v), "at", now); err == nil {
			t.Errorf("%v should be refused", v)
		}
	}
	if _, err := formWhen(newFormRequest(url.Values{"at_date": {"2026-01-15"}, "at_time": {"11:59"}}), "at", now); err != errPickPast {
		t.Errorf("a time in the past gives its own message: %v", err)
	}
}

// When summer time starts the clocks skip an hour: that time is refused, not quietly moved. When they go back,
// the hour that repeats is accepted (the first of the two).
func TestFormWhenAtDaylightSavingChanges(t *testing.T) {
	loc, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Skip("no time zone data")
	}
	old := time.Local
	time.Local = loc
	defer func() { time.Local = old }()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, loc)
	// 2026-03-29: 01:00 UTC the clocks go from 01:00 to 02:00, so 01:30 does not exist
	if _, err := formWhen(newFormRequest(url.Values{"at_date": {"2026-03-29"}, "at_time": {"01:30"}}), "at", now); err != errPickNoSuch {
		t.Errorf("a skipped time must be refused with its own message: %v", err)
	}
	if got, err := formWhen(newFormRequest(url.Values{"at_date": {"2026-03-29"}, "at_time": {"02:30"}}), "at", now); err != nil || got.Hour() != 2 {
		t.Errorf("the hour after the jump is fine: %v %v", got, err)
	}
	// 2026-10-25: at 02:00 the clocks go back to 01:00, so 01:30 happens twice
	if got, err := formWhen(newFormRequest(url.Values{"at_date": {"2026-10-25"}, "at_time": {"01:30"}}), "at", now); err != nil || got.Hour() != 1 || got.Minute() != 30 {
		t.Errorf("a repeated time is accepted once: %v %v", got, err)
	}
}

func TestClockPickerFallsBackToNativeInputsAndShowsTheZone(t *testing.T) {
	h := newHarness(t)
	h.login()
	_, body, _ := h.get("/settings")
	for _, want := range []string{`class="tpick"`, `<input type="time" name="scan_time"`, `/static/clockpick.js`, `data-clock="24"`, `name="clock" value="24" checked`} {
		if !strings.Contains(body, want) {
			t.Errorf("settings lacks %q", want)
		}
	}
	if !strings.Contains(body, zoneName()) {
		t.Error("the time zone must be shown next to the value")
	}
}

func TestClockSettingIsSavedAndReachesEveryPage(t *testing.T) {
	h := newHarness(t)
	h.login()
	tok := h.csrf("/settings")
	form := url.Values{"csrf": {tok}, "action": {"general"}, "refresh": {"daily"}, "scan_time": {"04:15"}, "clock": {"12"}, "alert_mode": {"daily"}, "weekly_day": {"Monday"},
		"arm_hours": {"24"}, "live_every": {"60"}, "hold_days": {"7"}, "session_hours": {"12"}}
	if c, body, _ := h.post("/settings", form); c != 303 {
		t.Fatalf("save: %d %s", c, body[:min(len(body), 300)])
	}
	if h.st.Setting("clock", "") != "12" || h.st.Setting("scan_time", "") != "04:15" {
		t.Fatal("clock and check time must be saved")
	}
	if _, body, _ := h.get("/"); !strings.Contains(body, `data-clock="12"`) {
		t.Fatal("every page must tell the picker which clock to use")
	}
	form.Set("scan_time", "25:99")
	if c, _, _ := h.post("/settings", form); c != 400 {
		t.Fatalf("a bad time is refused: %d", c)
	}
}
