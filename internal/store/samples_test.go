package store

import (
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

func TestSamplesThrottleAndPrune(t *testing.T) {
	s := open(t)
	id, _ := s.CreateTarget("Rack", "proxmox", map[string]string{})
	now := time.Now()
	res := []checks.Resource{
		{Name: "pve1", Type: "node", CPUPct: 12.5, MemUsed: 50, MemMax: 100, DiskUsed: 1, DiskMax: 4},
		{Name: "web (100)", Type: "qemu", CPUPct: 99, MemUsed: 1, MemMax: 0},
		{Name: "ignored", Type: "container"},
	}
	s.AddSamples(id, now.Add(-time.Hour), res)
	s.AddSamples(id, now.Add(-50*time.Minute), res) // inside the throttle window: dropped
	s.AddSamples(id, now.Add(-30*time.Minute), res)
	names, by := s.Samples(id, now.Add(-2*time.Hour))
	if len(names) != 2 || len(by["pve1"]) != 2 {
		t.Fatalf("names=%v by=%v", names, by)
	}
	p := by["pve1"][0]
	if p.CPU != 125 || p.Mem != 500 || p.Disk != 250 {
		t.Fatalf("pve1 sample: %+v", p)
	}
	if q := by["web (100)"][0]; q.Mem != -1 || q.Disk != -1 {
		t.Fatalf("unknown values must be -1: %+v", q)
	}
	s.AddSamples(id, now.AddDate(0, 0, -SampleDays-1), res)
	s.Prune(now)
	if _, by := s.Samples(id, now.AddDate(0, 0, -30)); len(by["pve1"]) != 2 {
		t.Fatalf("old samples were not pruned: %v", by)
	}
}
