package web

import "sort"

// fitPlace is where an item sits on the Overview outside edit mode: a row of widgets always reaches both
// edges of the board and shares one height. Edit mode keeps the exact places that were saved.
type fitPlace struct{ X, W, RH int }

// fitPlaces works out, for every item, a column start and width with no gaps in its row, and the tallest
// set height of that row (so every widget of a row can grow to the same cap).
//
// A "band" is a run of items that overlap in height; inside a band, items that overlap in width form a
// column (stacked widgets). The columns of a band are stretched left to right to fill all cols columns:
// a gap left by a removed or merged widget is taken by the widget before it. Items that do not span their
// whole column keep their own place. A board saved before widgets were merged is tidied the same way,
// without changing what was saved.
func fitPlaces(items []boardItem, cols int) map[string]fitPlace {
	out := map[string]fitPlace{}
	idx := make([]int, len(items))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		x, y := items[idx[a]].P, items[idx[b]].P
		if x.Y != y.Y {
			return x.Y < y.Y
		}
		return x.X < y.X
	})
	for i := 0; i < len(idx); {
		j, bottom := i, 0
		for j < len(idx) {
			p := items[idx[j]].P
			if j > i && p.Y >= bottom && !stackedUnder(items, idx[i:j], p, cols) {
				break
			}
			if p.Y+p.H > bottom {
				bottom = p.Y + p.H
			}
			j++
		}
		band := idx[i:j]
		i = j
		rh := 1
		for _, k := range band {
			if items[k].P.H > rh {
				rh = items[k].P.H
			}
		}
		sort.SliceStable(band, func(a, b int) bool { return items[band[a]].P.X < items[band[b]].P.X })
		type col struct {
			x0, x1 int
			ids    []int
		}
		var cs []col
		for _, k := range band {
			p := items[k].P
			if n := len(cs); n > 0 && p.X < cs[n-1].x1 {
				if p.X+p.W > cs[n-1].x1 {
					cs[n-1].x1 = p.X + p.W
				}
				cs[n-1].ids = append(cs[n-1].ids, k)
				continue
			}
			cs = append(cs, col{p.X, p.X + p.W, []int{k}})
		}
		for c := range cs {
			nx0, nx1 := cs[c].x0, cs[c].x1
			if c == 0 {
				nx0 = 0
			}
			if c == len(cs)-1 {
				nx1 = cols
			} else {
				nx1 = cs[c+1].x0
			}
			for _, k := range cs[c].ids {
				p := items[k].P
				fp := fitPlace{X: p.X, W: p.W, RH: rh}
				if p.X == cs[c].x0 && p.X+p.W == cs[c].x1 { // spans its whole column
					fp.X, fp.W = nx0, nx1-nx0
				}
				if fp.X+fp.W > cols {
					fp.W = cols - fp.X
				}
				if fp.W < 1 {
					fp.W = 1
				}
				out[items[k].Key] = fp
			}
		}
	}
	return out
}

// stackedUnder says whether p sits directly under an item of the band, inside that item's columns, in a
// band that has several columns: a widget stacked below another (a button under a list), which belongs
// to the same row of the board and not to a new one.
func stackedUnder(items []boardItem, band []int, p Place, cols int) bool {
	if len(band) < 2 {
		return false
	}
	for _, k := range band {
		q := items[k].P
		if q.Y+q.H == p.Y && p.X >= q.X && p.X+p.W <= q.X+q.W && q.W < cols && !(p.X == 0 && p.W >= cols) {
			return true
		}
	}
	return false
}
