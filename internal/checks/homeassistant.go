package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// HAUpdate is one update.* entity of Home Assistant: Core, the operating system, an add-on, a device ...
type HAUpdate struct {
	Entity, State, Name, Installed, Latest, URL, Skipped string
	Features                                             int  // what it supports: 1 can be installed from outside, 8 can make a backup first
	Busy                                                 bool // it is installing now
}

// Waiting is true for an update the owner has not skipped.
func (u HAUpdate) Waiting() bool {
	return u.State == "on" && (u.Skipped == "" || u.Skipped != u.Latest)
}

// Text is how an update is listed: name, the installed version and the new one.
func (u HAUpdate) Text() string {
	return fmt.Sprintf("%s %s -> %s", u.Name, u.Installed, u.Latest)
}

// HAStatus is an answer of Home Assistant other than 200.
type HAStatus int

func (c HAStatus) Error() string { return fmt.Sprintf("home assistant: HTTP %d", int(c)) }

// HAUpdates reads the update.* entities via GET /api/states.
func HAUpdates(ctx context.Context, c *http.Client, baseURL, token string) ([]HAUpdate, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", baseURL+"/api/states", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, HAStatus(resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	var states []struct {
		EntityID   string `json:"entity_id"`
		State      string
		Attributes json.RawMessage `json:"attributes"`
	}
	if err := json.Unmarshal(body, &states); err != nil {
		return nil, err
	}
	var out []HAUpdate
	for _, s := range states {
		if !strings.HasPrefix(s.EntityID, "update.") {
			continue
		}
		var a struct {
			FriendlyName     string `json:"friendly_name"`
			InstalledVersion string `json:"installed_version"`
			LatestVersion    string `json:"latest_version"`
			ReleaseURL       string `json:"release_url"`
			SkippedVersion   string `json:"skipped_version"`
			Features         int    `json:"supported_features"`
			InProgress       any    `json:"in_progress"` // true, or a percentage in older versions
		}
		if err := json.Unmarshal(s.Attributes, &a); err != nil {
			return nil, err
		}
		u := HAUpdate{Entity: s.EntityID, State: s.State, Name: a.FriendlyName, Installed: a.InstalledVersion, Latest: a.LatestVersion, URL: a.ReleaseURL, Skipped: a.SkippedVersion,
			Features: a.Features, Busy: a.InProgress != nil && a.InProgress != false}
		if u.Name == "" {
			u.Name = s.EntityID
		}
		out = append(out, u)
	}
	return out, nil
}

// HomeAssistant lists the updates that wait in Home Assistant.
func HomeAssistant(ctx context.Context, c *http.Client, baseURL, token string) Result {
	r := Result{System: "homeassistant", Checked: time.Now()}
	us, err := HAUpdates(ctx, c, baseURL, token)
	if err != nil {
		r.Err = err
		return r
	}
	for _, u := range us {
		if !u.Waiting() {
			continue
		}
		r.Pending = append(r.Pending, u.Text())
		if u.URL != "" {
			r.Notes = append(r.Notes, u.Name+": "+u.URL)
		}
	}
	return r
}
