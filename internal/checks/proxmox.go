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

type pveApt struct {
	Package, OldVersion, Version, Origin, Title string
}

// Proxmox lists pending apt updates for a node using an API token.
// Needs Sys.Audit (pve-manager >= 9.2.31) or Sys.Modify on older versions.
func Proxmox(ctx context.Context, c *http.Client, baseURL, node, tokenID, secret string) Result {
	r := Result{System: "proxmox:" + node, Checked: time.Now()}
	req, err := newRequest(ctx, "GET", fmt.Sprintf("%s/api2/json/nodes/%s/apt/update", baseURL, url.PathEscape(node)), nil)
	if err != nil {
		r.Err = err
		return r
	}
	req.Header.Set("Authorization", fmt.Sprintf("PVEAPIToken=%s=%s", tokenID, secret))
	resp, err := c.Do(req)
	if err != nil {
		r.Err = err
		return r
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == 403:
		r.Err = fmt.Errorf("403: token needs Sys.Audit on /nodes/%s (Sys.Modify before pve-manager 9.2.31)", node)
		return r
	case resp.StatusCode != 200:
		r.Err = fmt.Errorf("proxmox: HTTP %d", resp.StatusCode)
		return r
	}
	var out struct{ Data []pveApt }
	if err := json.Unmarshal(body, &out); err != nil {
		r.Err = fmt.Errorf("proxmox: bad JSON: %w", err)
		return r
	}
	kernel := false
	for _, p := range out.Data {
		r.Pending = append(r.Pending, fmt.Sprintf("%s %s -> %s", p.Package, p.OldVersion, p.Version))
		// proxmox-kernel-helper is a tool, not a kernel: it needs no reboot
		if (strings.HasPrefix(p.Package, "proxmox-kernel") || strings.HasPrefix(p.Package, "pve-kernel")) && !strings.HasSuffix(p.Package, "-helper") {
			kernel = true
		}
	}
	if kernel {
		r.Notes = append(r.Notes, "new kernel pending: reboot needed after upgrade")
	}
	return r
}

// ProxmoxCheck combines the apt list with node, guest and storage figures from
// /cluster/resources (readable with the PVEAuditor role). A failure to read the
// figures is a note, not a failed check.
func ProxmoxCheck(ctx context.Context, c *http.Client, baseURL, node, tokenID, secret string) Result {
	r := Proxmox(ctx, c, baseURL, node, tokenID, secret)
	// A 403 on the apt list still leaves the figures readable (PVEAuditor); any other failure,
	// including an unreachable host, ends here instead of waiting on a second request.
	if r.Err != nil && !strings.HasPrefix(r.Err.Error(), "403") {
		return r
	}
	res, err := ProxmoxResources(ctx, c, baseURL, tokenID, secret)
	if err != nil {
		r.Notes = append(r.Notes, "status and usage unavailable: "+err.Error())
		return r
	}
	r.Resources = res
	r.Found, r.FoundAll = PVEFound(res), len(res) > 0 // an empty reply is a token without rights, not an empty host
	guestAddrs(ctx, c, baseURL, tokenID, secret, r.Found)
	return r
}

func ProxmoxResources(ctx context.Context, c *http.Client, baseURL, tokenID, secret string) ([]Resource, error) {
	req, err := newRequest(ctx, "GET", baseURL+"/api2/json/cluster/resources", nil)
	if err != nil {
		return nil, err
	}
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
			Type    string
			Name    string
			Node    string
			Storage string
			VMID    int
			Status  string
			CPU     float64
			Mem     int64
			MaxMem  int64
			Disk    int64
			MaxDisk int64
			Uptime  int64
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return nil, err
	}
	var res []Resource
	for _, d := range out.Data {
		switch d.Type {
		case "node", "qemu", "lxc":
			name := d.Name
			if d.Type == "node" {
				name = d.Node
			} else {
				name = fmt.Sprintf("%s (%d)", d.Name, d.VMID)
			}
			res = append(res, Resource{Name: name, Type: d.Type, Status: d.Status, CPUPct: d.CPU * 100,
				MemUsed: d.Mem, MemMax: d.MaxMem, DiskUsed: d.Disk, DiskMax: d.MaxDisk, Uptime: d.Uptime, Node: d.Node})
		case "storage":
			res = append(res, Resource{Name: d.Storage, Type: "storage", Status: d.Status, DiskUsed: d.Disk, DiskMax: d.MaxDisk, Detail: d.Node})
		}
	}
	return res, nil
}
