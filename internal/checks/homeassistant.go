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

// HomeAssistant lists update.* entities whose state is "on" via GET /api/states.
func HomeAssistant(ctx context.Context, c *http.Client, baseURL, token string) Result {
	r := Result{System: "homeassistant", Checked: time.Now()}
	req, _ := http.NewRequestWithContext(ctx, "GET", baseURL+"/api/states", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.Do(req)
	if err != nil {
		r.Err = err
		return r
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		r.Err = fmt.Errorf("home assistant: HTTP %d", resp.StatusCode)
		return r
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	var states []struct {
		EntityID   string `json:"entity_id"`
		State      string
		Attributes struct {
			Title            string `json:"title"`
			FriendlyName     string `json:"friendly_name"`
			InstalledVersion string `json:"installed_version"`
			LatestVersion    string `json:"latest_version"`
			ReleaseURL       string `json:"release_url"`
			SkippedVersion   string `json:"skipped_version"`
		} `json:"attributes"`
	}
	if err := json.Unmarshal(body, &states); err != nil {
		r.Err = err
		return r
	}
	for _, s := range states {
		if !strings.HasPrefix(s.EntityID, "update.") || s.State != "on" {
			continue
		}
		a := s.Attributes
		if a.SkippedVersion != "" && a.SkippedVersion == a.LatestVersion {
			continue
		}
		name := a.FriendlyName
		if name == "" {
			name = s.EntityID
		}
		r.Pending = append(r.Pending, fmt.Sprintf("%s %s -> %s", name, a.InstalledVersion, a.LatestVersion))
		if a.ReleaseURL != "" {
			r.Notes = append(r.Notes, name+": "+a.ReleaseURL)
		}
	}
	return r
}
