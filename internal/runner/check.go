// Package runner turns stored systems into checks, runs them on a schedule and
// decides what is worth an alert.
package runner

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

// Kinds are the system types Lighthouse can check.
var Kinds = []string{"proxmox", "truenas", "homeassistant", "linux", "docker"}

// RunCheck runs one check from stored configuration. It never panics on bad
// configuration: problems come back as Result.Err.
func RunCheck(ctx context.Context, kind string, cfg map[string]string, secret []byte) checks.Result {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var r checks.Result
	var certURL string
	switch kind {
	case "proxmox":
		certURL = cfg["url"]
		if checks.Live(ctx) { // live status: figures only, no apt list
			res, err := checks.ProxmoxResources(ctx, checks.HTTPClient(TLSFor(cfg), 30*time.Second), strings.TrimRight(cfg["url"], "/"), cfg["token_id"], string(secret))
			r = checks.Result{System: "proxmox", Checked: time.Now(), Resources: res, Err: err}
			break
		}
		r = checks.ProxmoxCheck(ctx, checks.HTTPClient(TLSFor(cfg), 30*time.Second), strings.TrimRight(cfg["url"], "/"), cfg["node"], cfg["token_id"], string(secret))
		r.System = "proxmox"
	case "truenas":
		certURL = truenasURL(cfg["host"])
		r = checks.TrueNAS(ctx, TLSFor(cfg), certURL+"/api/current", string(secret))
	case "homeassistant":
		certURL = cfg["url"]
		r = checks.HomeAssistant(ctx, checks.HTTPClient(TLSFor(cfg), 30*time.Second), strings.TrimRight(cfg["url"], "/"), string(secret))
	case "linux":
		r = checks.AptKey(ctx, withPort(cfg["addr"], "22"), cfg["user"], secret, cfg["host_key"], cfg["refresh"] == "1")
	case "docker":
		manual := map[string]bool{}
		for _, n := range strings.Split(cfg["manual_only"], ",") {
			if n = strings.TrimSpace(n); n != "" {
				manual[n] = true
			}
		}
		r = checks.Docker(ctx, checks.HTTPClient(nil, 60*time.Second), cfg["url"], checks.DockerOpts{ManualOnly: manual, Stats: cfg["stats"] != "0", Host: DockerHost(cfg)})
	default:
		r = checks.Result{Checked: time.Now(), Err: fmt.Errorf("unknown system type %q", kind)}
	}
	if r.Err != nil {
		r.Err = hint(r.Err)
	} else if certURL != "" && !checks.Live(ctx) {
		if n := checks.CertNote(ctx, certURL, 21); n != "" {
			r.Notes = append(r.Notes, n)
		}
	}
	return r
}

// DockerHost is the address of the machine a Docker system runs on, for links to published ports: the one
// typed, else the one used for updates, else the proxy's own address when that is an IP address.
func DockerHost(cfg map[string]string) string {
	for _, a := range []string{cfg["host_addr"], cfg["patch_addr"]} {
		if a = strings.TrimSpace(a); a != "" {
			if h, _, err := net.SplitHostPort(a); err == nil {
				a = h
			}
			return strings.Trim(a, "[]")
		}
	}
	if u, err := url.Parse(cfg["url"]); err == nil && net.ParseIP(u.Hostname()) != nil && !net.ParseIP(u.Hostname()).IsLoopback() {
		return u.Hostname()
	}
	return ""
}

func TLSFor(cfg map[string]string) *tls.Config {
	if pin := strings.ToLower(strings.TrimSpace(cfg["tls_pin"])); pin != "" {
		return checks.PinnedTLS(pin)
	}
	return nil // normal verification with the system roots
}

func truenasURL(host string) string {
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "wss://") {
		return strings.TrimRight(host, "/")
	}
	host = strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://")
	return "wss://" + strings.TrimRight(host, "/")
}

func withPort(addr, def string) string {
	addr = strings.TrimSpace(addr)
	if _, _, err := net.SplitHostPort(addr); err == nil {
		return addr // already host:port or [v6]:port
	}
	return net.JoinHostPort(strings.Trim(addr, "[]"), def)
}

// hint adds the likely fix to errors people hit most often.
func hint(err error) error {
	m := err.Error()
	switch {
	case strings.Contains(m, "x509:") || strings.Contains(m, "certificate signed by unknown authority"):
		return fmt.Errorf("%w (self-signed certificate? use \"Fetch certificate\" and pin its fingerprint)", err)
	case strings.Contains(m, "pinned"):
		return fmt.Errorf("%w (the certificate changed: re-fetch it if that was expected)", err)
	case strings.Contains(m, "connection refused"), strings.Contains(m, "no route to host"), strings.Contains(m, "i/o timeout"):
		return fmt.Errorf("%w (is the address right and the firewall open from this host?)", err)
	}
	return err
}
