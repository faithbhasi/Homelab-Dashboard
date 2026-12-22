package store

import "time"

// LastUpdates is when each system's updates last went through: the newest successful OS or container
// update job of every target, by target id. Containers are listed by "<target id>/<name>" too.
func (s *Store) LastUpdates() map[string]time.Time {
	out := map[string]time.Time{}
	rows, err := s.db.Query(`SELECT target_id, subject, MAX(CASE WHEN finished>0 THEN finished ELSE last_run END)
		FROM jobs WHERE kind IN ('os','container') AND last_ok=1 GROUP BY target_id, subject`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, t int64
		var subj string
		if rows.Scan(&id, &subj, &t) != nil || t <= 0 {
			continue
		}
		at := time.Unix(t, 0)
		k := itoa(id)
		if subj != "" {
			k += "/" + subj
		}
		out[k] = at
		if cur, ok := out[itoa(id)]; !ok || at.After(cur) {
			out[itoa(id)] = at
		}
	}
	return out
}
