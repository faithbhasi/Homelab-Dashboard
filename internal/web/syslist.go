package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// sysListData builds everything the shared systems table needs. The Systems page uses it with no prefix, as a
// tree with filters and actions; the Overview uses the prefix "sl_", sorts, and offers Start and Stop.
func (s *Server) sysListData(w http.ResponseWriter, r *http.Request, prefix, base string, page bool) map[string]any {
	cs, _ := s.cards()
	v := parseSysView(r, prefix)
	if q := r.URL.Query(); q.Has(prefix + "sort") {
		dir := "asc"
		if v.Desc {
			dir = "desc"
		}
		http.SetCookie(w, &http.Cookie{Name: sortCookie(prefix), Value: v.Sort + "." + dir, Path: base, HttpOnly: true, Secure: s.Secure, SameSite: http.SameSiteLaxMode, MaxAge: 365 * 86400})
	}
	var live map[string]*ctrlInfo
	var errs []string
	if page {
		live, errs = s.liveControls(r.Context())
	} else {
		var up []int64 // the Overview does not wait for a host that is off
		for _, c := range cs {
			if c.R != nil && c.R.OK && c.T.Config["control"] == "1" {
				up = append(up, c.T.ID)
			}
		}
		if len(up) > 0 {
			ctx, cancel := context.WithTimeout(r.Context(), time.Second)
			defer cancel()
			live, _ = s.liveControls(ctx, up...)
		}
	}
	groups := s.buildSystems(cs, live)
	var rows []sysRow
	if page {
		rows = v.tree(groups, s.runsOn())
	} else {
		rows = v.flat(groups)
	}
	hosts := map[string]bool{}
	for _, g := range groups {
		for _, c := range g.Children {
			hosts[c.Host] = true
		}
	}
	return map[string]any{"V": v, "Rows": rows, "Page": page, "Base": base, "AnyHosts": len(cs) > 0, "CtlErrs": errs, "Heads": v.heads(r.URL, base, page, hosts)}
}

type colOpt struct {
	Label, Href string
	On          bool
}

type colHead struct {
	Key, Label, Href, Aria string
	Num, On                bool
	Sorts, Filters         []colOpt
	Clear                  string
}

// heads are the column headings: a click sorts, and on the Systems page the arrow opens the column's choices.
func (v sysView) heads(u *url.URL, base string, filters bool, hosts map[string]bool) []colHead {
	link := func(set ...string) string { // the page as it is, with these parameters changed
		q := u.Query()
		for _, k := range []string{"m", "auto", "edit", "add", "k"} {
			q.Del(k)
		}
		for i := 0; i < len(set); i += 2 {
			q.Del(v.P + set[i])
			if set[i+1] != "" {
				q.Set(v.P+set[i], set[i+1])
			}
		}
		return base + qmark(q.Encode())
	}
	names := make([]string, 0, len(hosts))
	for h := range hosts {
		names = append(names, h)
	}
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	opts := func(param, cur string, kv ...string) (out []colOpt, clear string) {
		for i := 0; i < len(kv); i += 2 {
			out = append(out, colOpt{kv[i+1], link(param, kv[i]), kv[i] == cur})
		}
		if cur != "" {
			clear = link(param, "")
		}
		return
	}
	var out []colHead
	for _, c := range sysCols {
		h := colHead{Key: c.Key, Label: c.Label, Num: c.Num, Aria: "none"}
		desc := c.Desc
		if v.Sort == c.Key {
			desc = !v.Desc
			h.Aria = map[bool]string{true: "descending", false: "ascending"}[v.Desc]
		}
		dir := map[bool]string{true: "desc", false: "asc"}
		h.Href = link("sort", c.Key, "dir", dir[desc])
		if filters {
			words := [2]string{"A to Z", "Z to A"}
			switch c.Key {
			case "cpu", "ram", "disk", "updates":
				words = [2]string{"Lowest first", "Highest first"}
			case "uptime":
				words = [2]string{"Shortest first", "Longest first"}
			case "checked", "patched":
				words = [2]string{"Oldest first", "Newest first"}
			}
			for i, d := range []bool{false, true} {
				h.Sorts = append(h.Sorts, colOpt{words[i], link("sort", c.Key, "dir", dir[d]), v.Sort == c.Key && v.Desc == d})
			}
			switch c.Key {
			case "name":
				h.Filters, h.Clear = opts("type", v.Type, "host", "Hosts", "vm", "VMs", "lxc", "LXCs", "container", "Containers")
			case "status":
				h.Filters, h.Clear = opts("state", v.State, "running", "Online", "waiting", "Update or restart waiting", "stopped", "Off, failed or unreachable")
			case "updates":
				h.Filters, h.Clear = opts("updates", v.Updates, "pending", "Available", "current", "Up to date", "failed", "Could not check")
			case "host":
				var kv []string
				for _, n := range names {
					kv = append(kv, n, n)
				}
				h.Filters, h.Clear = opts("host", v.Host, kv...)
			}
			h.On = h.Clear != ""
		}
		out = append(out, h)
	}
	return out
}
