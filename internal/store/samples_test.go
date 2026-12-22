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
		{Name: "ignored", Type: "image"},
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

func TestSamplesFollowTheRefreshInterval(t *testing.T) {
	s := open(t)
	id, _ := s.CreateTarget("Box", "docker", map[string]string{})
	now := time.Now()
	res := []checks.Resource{{Name: "web", Type: "container", CPUPct: 7.5, MemUsed: 10, MemMax: 100}}
	// a one minute poll gives one sample a minute, a longer gap is cut to the usual 15 minutes
	s.AddSamplesEvery(id, now.Add(-3*time.Minute), res, time.Minute-time.Second)
	s.AddSamplesEvery(id, now.Add(-150*time.Second), res, time.Minute-time.Second) // too soon
	s.AddSamplesEvery(id, now.Add(-2*time.Minute), res, time.Minute-time.Second)
	_, by := s.Samples(id, now.Add(-time.Hour))
	if len(by["web"]) != 2 {
		t.Fatalf("container samples: %v", by["web"])
	}
	if by["web"][0].CPU != 75 || by["web"][0].Disk != -1 {
		t.Fatalf("container sample: %+v", by["web"][0])
	}
	// the keep time is a setting: 1 day deletes what is older
	s.SetSetting("sample_days", "1")
	s.AddSamplesEvery(id, now.Add(-30*time.Hour), res, 0)
	s.Prune(now)
	if _, by := s.Samples(id, now.AddDate(0, 0, -30)); len(by["web"]) != 2 {
		t.Fatalf("one day of history must drop the older sample: %v", by["web"])
	}
	if s.SampleKeepDays() != 1 {
		t.Fatal("keep days")
	}
}

func TestSampleRowCapDeletesTheOldestFirst(t *testing.T) {
	s := open(t)
	id, _ := s.CreateTarget("Rack", "proxmox", map[string]string{})
	old := SampleRowCap
	SampleRowCap = 5
	t.Cleanup(func() { SampleRowCap = old })
	now := time.Now()
	for i := 0; i < 12; i++ {
		s.AddSamplesEvery(id, now.Add(-time.Duration(12-i)*time.Minute), []checks.Resource{{Name: "web", Type: "container", CPUPct: float64(i)}}, 0)
	}
	s.Prune(now)
	_, by := s.Samples(id, now.Add(-time.Hour))
	if len(by["web"]) != 5 || by["web"][0].CPU != 70 {
		t.Fatalf("the cap keeps the newest five: %v", by["web"])
	}
}
