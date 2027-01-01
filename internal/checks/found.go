package checks

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Found is one container, VM or LXC as Docker or Proxmox reports it.
type Found struct {
	Kind    string // container, qemu or lxc
	Key     string // the container name, or the vmid
	Name    string
	Project string // the Compose project, if any
	Group   string // the group it is shown in, when that is not the project
	State   string
	Image   string
	Node    string   // the Proxmox node
	Links   []string // the addresses a browser could open it at
	Addrs   []string // the IP addresses of a VM or LXC

	Version string    // changes when it is updated: an image id, or the installed version
	Waiting []string  // the updates that wait, each as "name version"
	Patched time.Time // from the package history of the machine, where it has one
	Created time.Time // of a container
}

type dockerPort struct {
	IP                      string
	PrivatePort, PublicPort int
	Type                    string
}

type dockerNet struct{ IPAddress, NetworkID string }

// DockerFound lists the containers of a Docker host. host is the address of that machine as a browser on
// the home network reaches it; without it no published port can be turned into a link.
func DockerFound(ctx context.Context, c *http.Client, base, host string) ([]Found, error) {
	base = strings.TrimRight(base, "/")
	var list []dockerContainer
	if err := getJSON(ctx, c, base+"/containers/json?all=1", &list); err != nil {
		return nil, err
	}
	return foundContainers(list, dockerDrivers(ctx, c, base), host), nil
}

// dockerDrivers maps a network id to its driver. Most socket proxies block /networks: then it is empty.
func dockerDrivers(ctx context.Context, c *http.Client, base string) map[string]string {
	var nets []struct{ Id, Driver string }
	out := map[string]string{}
	if getJSON(ctx, c, base+"/networks", &nets) == nil {
		for _, n := range nets {
			out[n.Id] = n.Driver
		}
	}
	return out
}

func foundContainers(list []dockerContainer, drivers map[string]string, host string) []Found {
	out := make([]Found, 0, len(list))
	for _, ct := range list {
		n := ctName(ct)
		var made time.Time
		if ct.Created > 0 {
			made = time.Unix(ct.Created, 0)
		}
		out = append(out, Found{Kind: "container", Key: n, Name: n, Project: ct.Labels["com.docker.compose.project"], State: ct.State, Image: ct.Image, Version: ct.ImageID, Created: made, Links: containerLinks(ct, drivers, host)})
	}
	return out
}

func containerLinks(ct dockerContainer, drivers map[string]string, host string) []string {
	var out []string
	add := func(ip string, port int) {
		if l := portLink(ip, port); !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	for _, n := range ct.NetworkSettings.Networks {
		if n.IPAddress == "" || !onHomeNetwork(n, drivers, host) {
			continue
		}
		some := false
		for _, p := range ct.Ports {
			if p.Type == "tcp" {
				add(n.IPAddress, p.PrivatePort)
				some = true
			}
		}
		if !some {
			add(n.IPAddress, 80)
		}
	}
	for _, p := range ct.Ports {
		if p.PublicPort == 0 || p.Type != "tcp" {
			continue
		}
		switch ip, err := netip.ParseAddr(p.IP); {
		case err == nil && ip.IsLoopback():
			// only the machine itself can open it
		case err == nil && !ip.IsUnspecified():
			add(p.IP, p.PublicPort)
		case host != "":
			add(host, p.PublicPort)
		}
	}
	slices.Sort(out)
	return out
}

// onHomeNetwork is true for a container with its own address on the home network (macvlan or ipvlan).
// shortcut: when the proxy hides the drivers, "in the host's own /24" stands in for them.
func onHomeNetwork(n dockerNet, drivers map[string]string, host string) bool {
	if d, ok := drivers[n.NetworkID]; ok {
		return d == "macvlan" || d == "ipvlan"
	}
	h, err := netip.ParseAddr(host)
	ip, err2 := netip.ParseAddr(n.IPAddress)
	if err != nil || err2 != nil || !h.Is4() {
		return false
	}
	p, _ := h.Prefix(24)
	return p.Contains(ip)
}

func portLink(ip string, port int) string {
	scheme := "http"
	if port == 443 || port == 8443 || port == 9443 {
		scheme = "https"
	}
	if strings.Contains(ip, ":") {
		ip = "[" + ip + "]"
	}
	if port == 80 || port == 443 {
		return scheme + "://" + ip
	}
	return fmt.Sprintf("%s://%s:%d", scheme, ip, port)
}

// PVEFound turns the guests in a Proxmox reading into found items.
func PVEFound(res []Resource) []Found {
	var out []Found
	for _, r := range res {
		if r.Type != "qemu" && r.Type != "lxc" {
			continue
		}
		i := strings.LastIndex(r.Name, " (") // "name (vmid)", see ProxmoxResources
		if i < 0 {
			continue
		}
		name, id := r.Name[:i], strings.TrimSuffix(r.Name[i+2:], ")")
		if _, err := strconv.Atoi(id); err != nil {
			continue
		}
		out = append(out, Found{Kind: r.Type, Key: id, Name: name, State: r.Status, Node: r.Node})
	}
	return out
}

var webClient = &http.Client{
	// Only "is this a web page" is read, and nothing is sent, so a self-signed certificate is fine.
	Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true, DialContext: (&net.Dialer{Timeout: time.Second}).DialContext},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Timeout:       4 * time.Second,
}

// WebPage returns the first of the links that answers as a web page, or "". A plain address whose server
// wants TLS comes back as https. seen is false for a guess: port 80 of a container none of whose ports can be
// reached from here. Docker keeps a container with its own address on the home network (macvlan) apart from
// everything on its own host, so Lighthouse cannot open it and the owner's browser can.
func WebPage(ctx context.Context, links []string) (link string, seen bool) {
	guess, reached := "", false
	for _, l := range links {
		ok, silent := isPage(ctx, l)
		if ok {
			return l, true
		}
		reached = reached || !silent
		if u, err := url.Parse(l); err == nil && u.Scheme == "http" && u.Port() == "" {
			guess = l
		}
		if rest, plain := strings.CutPrefix(l, "http://"); plain && !silent {
			if ok, _ := isPage(ctx, "https://"+rest); ok {
				return "https://" + rest, true
			}
		}
	}
	if reached || ctx.Err() != nil {
		return "", false
	}
	return guess, false
}

// isPage also reports whether the address stayed silent, so nobody waits for it twice.
func isPage(ctx context.Context, link string) (ok, silent bool) {
	req, err := http.NewRequestWithContext(ctx, "GET", link, nil)
	if err != nil {
		return false, false
	}
	req.Header.Set("Accept", "text/html")
	resp, err := webClient.Do(req)
	if err != nil {
		var ne net.Error
		return false, errors.As(err, &ne) && ne.Timeout() || errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH)
	}
	defer resp.Body.Close()
	io.CopyN(io.Discard, resp.Body, 512)
	return resp.StatusCode < 500 && (resp.StatusCode/100 == 3 || resp.StatusCode == 401 ||
		strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html")), false
}
