package checks

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProxmoxKernelNoteOnceAndNotForTheHelper(t *testing.T) {
	var kernels string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(kernels)) }))
	defer s.Close()
	kernels = `{"data":[{"Package":"proxmox-kernel-helper","OldVersion":"8.1.0","Version":"8.1.1"},{"Package":"curl","OldVersion":"1","Version":"2"}]}`
	r := Proxmox(context.Background(), s.Client(), s.URL, "pve", "root@pam!t", "x")
	if len(r.Notes) != 0 {
		t.Fatalf("the helper is not a kernel: %q", r.Notes)
	}
	kernels = `{"data":[{"Package":"proxmox-kernel-6.8","OldVersion":"1","Version":"2"},{"Package":"proxmox-kernel-6.11","OldVersion":"1","Version":"2"},{"Package":"pve-kernel-5.15","OldVersion":"1","Version":"2"}]}`
	r = Proxmox(context.Background(), s.Client(), s.URL, "pve", "root@pam!t", "x")
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "kernel") {
		t.Fatalf("one kernel note expected: %q", r.Notes)
	}
}

// An unreachable host fails after one wait, not two, so the page that adds a system still answers in time.
func TestProxmoxCheckDoesNotTryTwiceOnAnUnreachableHost(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	url := s.URL
	s.Close() // nothing listens any more
	start := time.Now()
	hits := 0
	c := &http.Client{Timeout: 2 * time.Second, Transport: roundTripFn(func(r *http.Request) (*http.Response, error) {
		hits++
		return http.DefaultTransport.RoundTrip(r)
	})}
	r := ProxmoxCheck(context.Background(), c, url, "pve", "root@pam!t", "x")
	if r.Err == nil || hits != 1 {
		t.Fatalf("err=%v after %d requests, want one failed request (%v)", r.Err, hits, time.Since(start))
	}
}

type roundTripFn func(*http.Request) (*http.Response, error)

func (f roundTripFn) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
