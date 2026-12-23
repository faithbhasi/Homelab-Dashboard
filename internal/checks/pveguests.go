package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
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

// guestAddrs fills in the IP addresses of the running guests, which is how a Docker host is matched with
// its VM. A VM only tells them through its guest agent, so one without it, or a token that may not ask,
// just has none.
func guestAddrs(ctx context.Context, c *http.Client, baseURL, tokenID, secret string, fs []Found) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i := range fs {
		if fs[i].State != "running" || fs[i].Node == "" {
			continue
		}
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			fs[i].Addrs = guestAddr(ctx, c, baseURL, tokenID, secret, fs[i])
		})
	}
	wg.Wait()
}

func guestAddr(ctx context.Context, c *http.Client, baseURL, tokenID, secret string, f Found) []string {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	path := "/lxc/" + f.Key + "/interfaces"
	if f.Kind == "qemu" {
		path = "/qemu/" + f.Key + "/agent/network-get-interfaces"
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", baseURL+"/api2/json/nodes/"+url.PathEscape(f.Node)+path, nil)
	req.Header.Set("Authorization", fmt.Sprintf("PVEAPIToken=%s=%s", tokenID, secret))
	resp, err := c.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var all []string
	d := json.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	if f.Kind == "qemu" {
		var o struct {
			Data struct {
				Result []struct {
					IPs []struct {
						IP string `json:"ip-address"`
					} `json:"ip-addresses"`
				}
			}
		}
		if resp.StatusCode != 200 || d.Decode(&o) != nil {
			return nil
		}
		for _, n := range o.Data.Result {
			for _, ip := range n.IPs {
				all = append(all, ip.IP)
			}
		}
	} else {
		var o struct {
			Data []struct{ Inet, Inet6 string }
		}
		if resp.StatusCode != 200 || d.Decode(&o) != nil {
			return nil
		}
		for _, n := range o.Data {
			all = append(all, n.Inet, n.Inet6)
		}
	}
	var out []string
	for _, a := range all {
		a, _, _ = strings.Cut(a, "/")
		if ip, err := netip.ParseAddr(a); err == nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
			out = append(out, ip.String())
		}
	}
	return out
}
