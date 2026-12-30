package store

import "time"

// LastUpdates is when each system's updates last went through: the newest successful OS or container
// update job of every target, by target id for its operating system and "<target id>/<name>" for a container.
func (s *Store) LastUpdates() map[string]time.Time {
	out := map[string]time.Time{}
	rows, err := s.db.Query(`SELECT target_id, CASE WHEN kind='os' THEN '' ELSE subject END AS subj, MAX(CASE WHEN finished>0 THEN finished ELSE last_run END)
		FROM jobs WHERE kind IN ('os','container') AND last_ok=1 GROUP BY target_id, subj`)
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
		k := itoa(id)
		if subj != "" {
			k += "/" + subj
		}
		out[k] = time.Unix(t, 0)
	}
	return out
}
