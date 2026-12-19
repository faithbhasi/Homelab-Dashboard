package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// Guest is one Proxmox VM or LXC container.
type Guest struct {
	Node, Type, Name, Status string // Type is "qemu" or "lxc"
	VMID                     int
	Template                 bool
}

// ProxmoxGuests lists every VM and LXC the (read-only) token can see.
func ProxmoxGuests(ctx context.Context, c *http.Client, baseURL, tokenID, secret string) ([]Guest, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(baseURL, "/")+"/api2/json/cluster/resources?type=vm", nil)
	req.Header.Set("Authorization", fmt.Sprintf("PVEAPIToken=%s=%s", tokenID, secret))
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("cluster/resources: HTTP %d (PVEAuditor role needed)", resp.StatusCode)
	}
	var out struct {
		Data []struct {
			Type, Name, Node, Status string
			VMID                     int
			Template                 int
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return nil, err
	}
	var gs []Guest
	for _, d := range out.Data {
		if d.Type == "qemu" || d.Type == "lxc" {
			gs = append(gs, Guest{Node: d.Node, Type: d.Type, Name: d.Name, Status: d.Status, VMID: d.VMID, Template: d.Template == 1})
		}
	}
	sort.Slice(gs, func(i, j int) bool {
		if gs[i].Node != gs[j].Node {
			return gs[i].Node < gs[j].Node
		}
		return gs[i].VMID < gs[j].VMID
	})
	return gs, nil
}

// PVEActions are the power actions Lighthouse can send. "shutdown" and "reboot" ask the guest
// politely; "stop" is the hard power-off.
var PVEActions = map[string]bool{"start": true, "shutdown": true, "reboot": true, "stop": true}

// ProxmoxControl sends one power action with a credential typed for this action only.
// Nothing else is ever written to Proxmox.
func ProxmoxControl(ctx context.Context, c *http.Client, baseURL string, g Guest, action, tokenID, secret string) error {
	if !PVEActions[action] {
		return fmt.Errorf("unknown action %q", action)
	}
	if g.Type != "qemu" && g.Type != "lxc" {
		return fmt.Errorf("unknown guest type %q", g.Type)
	}
	u := fmt.Sprintf("%s/api2/json/nodes/%s/%s/%d/status/%s", strings.TrimRight(baseURL, "/"), url.PathEscape(g.Node), g.Type, g.VMID, action)
	req, _ := http.NewRequestWithContext(ctx, "POST", u, nil)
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
		return fmt.Errorf("Proxmox did not accept that token (check the token ID and secret)")
	case 403:
		return fmt.Errorf("that token is not allowed to do this. It needs the VM.PowerMgmt privilege on /vms/%d (the PVEVMUser role has it)", g.VMID)
	}
	return fmt.Errorf("Proxmox answered HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
}
