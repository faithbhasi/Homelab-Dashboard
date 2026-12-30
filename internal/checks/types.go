// Package checks holds throwaway proof-of-concept update checkers.
// Each one is read-only and returns a Result.
package checks

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Resource is one guest, container, pool or node with its status and usage.
type Resource struct {
	Name     string  `json:"name"`
	Type     string  `json:"type"` // node, qemu, lxc, container, pool
	Status   string  `json:"status"`
	Failed   string  `json:"failed,omitempty"` // why it is not well, such as "exited with code 1"
	CPUPct   float64 `json:"cpu_pct"`          // of allocated CPUs, 0-100
	MemUsed  int64   `json:"mem_used"`
	MemMax   int64   `json:"mem_max"`
	HostMem  int64   `json:"host_mem,omitempty"`  // the memory of the machine a container runs on
	HostDisk int64   `json:"host_disk,omitempty"` // what is used on the disk of that machine
	DiskUsed int64   `json:"disk_used"`
	DiskMax  int64   `json:"disk_max"`
	Uptime   int64   `json:"uptime"` // seconds
	Detail   string  `json:"detail,omitempty"`
	Node     string  `json:"node,omitempty"` // the Proxmox node a guest runs on
}

// Off is true for something that is switched off. What failed or cannot be reached is not off.
func (x Resource) Off() bool {
	return x.Failed == "" && slices.Contains([]string{"exited", "stopped", "created", "paused"}, x.Status)
}

// Applying leaves out the lines ("name: ...") about containers that are off: an update would start them.
func Applying(lines []string, res []Resource) []string {
	return slices.DeleteFunc(slices.Clone(lines), func(l string) bool {
		name, _, ok := strings.Cut(l, ": ")
		return ok && slices.ContainsFunc(res, func(x Resource) bool { return x.Type == "container" && x.Name == name && x.Off() })
	})
}

// Packages are the lines of a Docker host about the machine itself. Those about a container start with "name: ".
func Packages(lines []string) []string {
	return slices.DeleteFunc(slices.Clone(lines), func(l string) bool { return strings.Contains(l, ": ") })
}

type Result struct {
	System    string
	Installed string
	Available string   // empty = up to date
	Pending   []string // human-readable pending items
	Notes     []string // reboot hints, release notes URL, etc.
	Resources []Resource
	// Partial means part of the check could not be done (one registry was unreachable, say), so the
	// pending list may be missing items that are really still pending.
	Partial bool
	// Found is what runs on this system. FoundAll means the list is complete, so what is not in it is gone.
	Found    []Found
	FoundAll bool
	Patched  time.Time // when packages were last upgraded, from the machine's own history
	Err      error     // a failed check is a state, not a crash
	Checked  time.Time
}

func (r Result) UpdateAvailable() bool { return r.Available != "" || len(r.Pending) > 0 }

// PinnedTLS trusts exactly one certificate, identified by SHA-256 of its DER bytes,
// instead of turning verification off (self-signed Proxmox/TrueNAS certs).
func PinnedTLS(fingerprintHex string) *tls.Config {
	return &tls.Config{
		InsecureSkipVerify: true, // chain checks replaced by the pin below
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("no certificate presented")
			}
			sum := sha256.Sum256(raw[0])
			if hex.EncodeToString(sum[:]) != fingerprintHex {
				return errors.New("certificate fingerprint does not match the pinned one")
			}
			return nil
		},
	}
}

func HTTPClient(tlsCfg *tls.Config, timeout time.Duration) *http.Client {
	// One connection per request: each call builds its own transport, and idle keep-alive
	// connections of a transport nobody uses again would stay open until the server closes them.
	return &http.Client{Timeout: timeout, Transport: &http.Transport{TLSClientConfig: tlsCfg, DisableKeepAlives: true}}
}

// newRequest is a request to an address that a person typed. One that cannot be read is an error to show, never a crash.
func newRequest(ctx context.Context, method, u string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, fmt.Errorf("the address of this system is not valid, look for a typing mistake in it: %w", err)
	}
	return req, nil
}
