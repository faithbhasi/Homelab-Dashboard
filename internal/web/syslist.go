package web

import (
	"net/http"
	"strings"
)

// sysListData builds everything the shared systems list needs: the rows, filtered and sorted from the
// query parameters that start with prefix, and the choices for the filter bar. The Systems page uses it with
// no prefix and the live controls; the Overview widget uses the prefix "sl_" and skips the live lookups.
func (s *Server) sysListData(r *http.Request, prefix, base string, live bool) map[string]any {
	cs, _ := s.cards()
	sortCards(cs)
	v := parseSysViewP(r, prefix)
	var liveMap map[string]*ctrlInfo
	var ctlErrs []string
	if live {
		liveMap, ctlErrs = s.liveControls(r.Context())
	}
	groups, flat := v.apply(s.buildSystems(cs, liveMap))
	if prefix != "" { // the Overview copy is read-only: actions live on the Systems page
		for i := range groups {
			groups[i].Host.RO = true
			for j := range groups[i].Children {
				groups[i].Children[j].RO = true
			}
		}
		for i := range flat {
			flat[i].RO = true
		}
	}
	var cats []catGroup
	if v.ByType {
		cats = categorise(flat) // after flat is marked read-only
	}
	hosts := make([]map[string]any, 0, len(cs))
	shown := 0
	for _, c := range cs {
		hosts = append(hosts, map[string]any{"ID": c.T.ID, "Name": c.T.Name})
	}
	if v.Group && !v.ByType {
		for _, g := range groups {
			shown += 1 + len(g.Children)
		}
	} else {
		shown = len(flat)
	}
	// the other parameters on the page stay when the list's own form is sent
	var keep []map[string]string
	for k, vals := range r.URL.Query() {
		if strings.HasPrefix(k, prefix) && (prefix != "" || isSysParam(k)) {
			continue
		}
		for _, x := range vals {
			keep = append(keep, map[string]string{"K": k, "V": x})
		}
	}
	return map[string]any{
		"V": v, "Cats": cats, "P": prefix, "Base": base, "Groups": groups, "Flat": flat, "Shown": shown, "AnyHosts": len(cs) > 0,
		"Hosts": hosts, "Keep": keep, "CtlErrs": ctlErrs, "Next": base + qmark(v.Query()),
		"Views": s.viewsFor(base), "CurQ": r.URL.RawQuery, "ViewPath": base, "Types": sysTypes, "States": sysStates, "UpdatesOpts": sysUpdates, "Sorts": sortLabels, "ColDefs": sysCols,
	}
}

func isSysParam(k string) bool {
	switch k {
	case "q", "type", "state", "updates", "mode", "sort", "group", "compact", "host", "col", "add":
		return true
	}
	return false
}
