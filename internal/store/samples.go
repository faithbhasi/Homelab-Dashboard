package store

import (
	"sort"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

// Resource trends: at most one sample per system every SampleEvery, kept SampleDays days. A few
// thousand tiny rows per system at most, so the database stays small.
const (
	SampleEvery = 15 * time.Minute
	SampleDays  = 7
)

// SampleRowCap is a hard limit on stored usage samples whatever the settings say; the oldest go first.
var SampleRowCap = 200000

// Sample is one reading of a node, guest or pool. Values are percent times ten, or -1 when unknown.
type Sample struct {
	TS             time.Time
	CPU, Mem, Disk int
}

func pct10(used, max int64) int {
	if max <= 0 {
		return -1
	}
	v := int(used * 1000 / max)
	if v > 1000 {
		v = 1000
	}
	return v
}

// AddSamples records the resources of one successful check, unless the system was sampled recently.
func (s *Store) AddSamples(targetID int64, now time.Time, res []checks.Resource) {
	s.AddSamplesEvery(targetID, now, res, SampleEvery)
}

// AddSamplesEvery is AddSamples with its own minimum gap between two samples of one system. A gap
// longer than SampleEvery is cut to it, so the history never has holes the poll did not cause.
func (s *Store) AddSamplesEvery(targetID int64, now time.Time, res []checks.Resource, gap time.Duration) {
	if gap > SampleEvery {
		gap = SampleEvery
	}
	var last int64
	s.db.QueryRow(`SELECT COALESCE(MAX(ts),0) FROM samples WHERE target_id=?`, targetID).Scan(&last)
	if d := now.Sub(time.Unix(last, 0)); last > 0 && d >= 0 && d < gap {
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	for _, r := range res {
		switch r.Type {
		case "node", "qemu", "lxc", "pool", "storage", "container":
		default:
			continue
		}
		cpu := -1
		if r.Type == "node" || r.Type == "qemu" || r.Type == "lxc" || r.Type == "container" {
			cpu = int(r.CPUPct * 10)
			if cpu < 0 {
				cpu = 0
			}
			if cpu > 1000 {
				cpu = 1000
			}
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO samples(target_id,name,ts,cpu,mem,disk) VALUES(?,?,?,?,?,?)`,
			targetID, r.Name, ts(now), cpu, pct10(r.MemUsed, r.MemMax), pct10(r.DiskUsed, r.DiskMax)); err != nil {
			return
		}
	}
	tx.Commit()
}

// Samples returns the readings of one system since a time, by resource name, oldest first.
func (s *Store) Samples(targetID int64, since time.Time) (names []string, by map[string][]Sample) {
	by = map[string][]Sample{}
	rows, err := s.db.Query(`SELECT name,ts,cpu,mem,disk FROM samples WHERE target_id=? AND ts>=? ORDER BY name, ts`, targetID, ts(since))
	if err != nil {
		return nil, by
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		var t int64
		var x Sample
		if rows.Scan(&n, &t, &x.CPU, &x.Mem, &x.Disk) != nil {
			continue
		}
		x.TS = time.Unix(t, 0)
		if _, ok := by[n]; !ok {
			names = append(names, n)
		}
		by[n] = append(by[n], x)
	}
	sort.Strings(names)
	return names, by
}

// SampleKeepDays is how long usage samples are kept: the sample_days setting, 1 day by default and 7 at most.
func (s *Store) SampleKeepDays() int {
	if s.Setting("sample_days", "1") == "7" {
		return 7
	}
	return 1
}
