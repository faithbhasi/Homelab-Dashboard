package web

import (
	"sort"
)

// topRow is one line of the Resources widget: a container, VM or LXC with its CPU and memory as bars.
type topRow struct {
	Name, Host, Kind string
	CPU, Mem         int // percent, 0 to 100
	MemText          string
}

// topResources lists the running containers, VMs and LXCs that use the most CPU, then memory, newest
// reading first (the live poll updates them), at most limit rows.
func (s *Server) topResources(cs []card, sys int64, by string, limit int) []topRow {
	var out []topRow
	for _, c := range cs {
		if (sys != 0 && c.T.ID != sys) || c.R == nil {
			continue
		}
		for _, r := range c.R.Resources {
			kind, label := kindFor(r.Type)
			if kind == "" || r.Status != "running" {
				continue
			}
			row := topRow{Name: r.Name, Host: c.T.Name, Kind: label, CPU: clampPct(r.CPUPct)}
			if r.MemMax > 0 {
				row.Mem = clampPct(float64(r.MemUsed) * 100 / float64(r.MemMax))
				row.MemText = fmtBytes(r.MemUsed) + " of " + fmtBytes(r.MemMax)
			}
			out = append(out, row)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if by == "mem" && out[i].Mem != out[j].Mem {
			return out[i].Mem > out[j].Mem
		}
		if out[i].CPU != out[j].CPU {
			return out[i].CPU > out[j].CPU
		}
		return out[i].Mem > out[j].Mem
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func clampPct(v float64) int {
	switch {
	case v < 0:
		return 0
	case v > 100:
		return 100
	}
	return int(v + 0.5)
}
