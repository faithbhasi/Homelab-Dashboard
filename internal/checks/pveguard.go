package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ProxmoxLastBackup returns the end time of the newest successful vzdump backup of a guest, read from
// the node's task list with the read-only token. It writes nothing.
func ProxmoxLastBackup(ctx context.Context, c *http.Client, baseURL, node string, vmid int, tokenID, secret string) (time.Time, error) {
	u := fmt.Sprintf("%s/api2/json/nodes/%s/tasks?typefilter=vzdump&vmid=%d&limit=50", strings.TrimRight(baseURL, "/"), url.PathEscape(node), vmid)
	req, err := newRequest(ctx, "GET", u, nil)
	if err != nil {
		return time.Time{}, err
	}
	req.Header.Set("Authorization", fmt.Sprintf("PVEAPIToken=%s=%s", tokenID, secret))
	resp, err := c.Do(req)
	if err != nil {
		return time.Time{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return time.Time{}, fmt.Errorf("Proxmox task list: HTTP %d (the read-only token needs Sys.Audit on /nodes/%s)", resp.StatusCode, node)
	}
	var out struct {
		Data []struct {
			EndTime int64  `json:"endtime"`
			Status  string `json:"status"`
			Type    string `json:"type"`
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return time.Time{}, err
	}
	var best int64
	for _, t := range out.Data {
		if t.Type == "vzdump" && t.Status == "OK" && t.EndTime > best {
			best = t.EndTime
		}
	}
	if best == 0 {
		return time.Time{}, nil
	}
	return time.Unix(best, 0), nil
}

// ProxmoxSnapshot takes a snapshot of a guest. It needs a token that is allowed VM.Snapshot.
func ProxmoxSnapshot(ctx context.Context, c *http.Client, baseURL, node, ctype string, vmid int, snap, tokenID, secret string) error {
	if ctype != "qemu" && ctype != "lxc" {
		return fmt.Errorf("unknown guest type %q", ctype)
	}
	form := url.Values{"snapname": {snap}, "description": {"Taken by Lighthouse before an update"}}
	u := fmt.Sprintf("%s/api2/json/nodes/%s/%s/%d/snapshot", strings.TrimRight(baseURL, "/"), url.PathEscape(node), ctype, vmid)
	req, err := newRequest(ctx, "POST", u, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", fmt.Sprintf("PVEAPIToken=%s=%s", tokenID, secret))
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	switch resp.StatusCode {
	case 200:
		return nil
	case 401:
		return fmt.Errorf("Proxmox did not accept the snapshot token")
	case 403:
		return fmt.Errorf("the snapshot token is not allowed to snapshot guest %d (it needs VM.Snapshot on /vms/%d)", vmid, vmid)
	}
	return fmt.Errorf("Proxmox answered HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
}
