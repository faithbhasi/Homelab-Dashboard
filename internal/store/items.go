package store

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
)

// Items are what runs on a system: containers, VMs and LXCs, plus one item of kind "host" for the system
// itself. Each keeps what was detected and, apart from it, what the owner typed, so a check can refresh the
// first without touching the second. Tiles are the apps of the overview; bookmarks
// were a kind of their own until foldBookmarks.
const itemSchema = `
CREATE TABLE IF NOT EXISTS items(
  id INTEGER PRIMARY KEY AUTOINCREMENT, target_id INTEGER NOT NULL, kind TEXT NOT NULL, project TEXT NOT NULL DEFAULT '', key TEXT NOT NULL,
  detected TEXT NOT NULL DEFAULT '{}', edited TEXT NOT NULL DEFAULT '{}',
  missing INTEGER NOT NULL DEFAULT 0, tile INTEGER NOT NULL DEFAULT 0, UNIQUE(target_id, kind, project, key));
CREATE TABLE IF NOT EXISTS apps(
  kind TEXT NOT NULL, id INTEGER NOT NULL, pos INTEGER NOT NULL, item_id INTEGER NOT NULL DEFAULT 0,
  detected TEXT NOT NULL DEFAULT '', edited TEXT NOT NULL DEFAULT '{}', PRIMARY KEY(kind, id));
`

// UpgradeCopy is the copy of the database taken before the items and apps tables were added. The daily
// clean-up of snapshots does not touch it.
const UpgradeCopy = "before-saved-details.db"

// migrateItems adds the two tables and moves the apps and bookmarks into them. The old settings stay where
// they are, so the version before this one still finds its data.
func migrateItems(db *sql.DB, path string) error {
	var has int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='items'`).Scan(&has); err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	if has > 0 {
		return nil
	}
	var old int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='settings'`).Scan(&old); err != nil {
		return err
	}
	if old > 0 {
		if err := copyFirst(db, filepath.Join(filepath.Dir(path), "backups")); err != nil {
			return fmt.Errorf("could not copy the database before upgrading it, so nothing was changed: %w", err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(itemSchema); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	if old > 0 {
		for kind, key := range map[string]string{"app": "apps", "bookmark": "bookmarks"} {
			var v string
			if err := tx.QueryRow(`SELECT v FROM settings WHERE k=?`, key).Scan(&v); err == sql.ErrNoRows {
				continue
			} else if err != nil {
				return err
			}
			var list []json.RawMessage
			if json.Unmarshal([]byte(v), &list) != nil {
				continue // it was not readable before either
			}
			if err := writeTiles(tx, kind, oldTiles(list)); err != nil {
				return fmt.Errorf("migrate %s: %w", key, err)
			}
		}
		// systems from before are asked about, not given tiles nobody wanted
		if _, err := tx.Exec(`INSERT OR IGNORE INTO settings(k,v) SELECT 'ask_tiles:'||id,'1' FROM targets`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// foldBookmarks makes every bookmark an app, after the apps and with an id of its own.
func foldBookmarks(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO apps(kind,id,pos,item_id,detected,edited)
		SELECT 'app', (SELECT coalesce(max(id),0) FROM apps WHERE kind='app') + row_number() OVER (ORDER BY pos),
			(SELECT coalesce(max(pos),-1) FROM apps WHERE kind='app') + row_number() OVER (ORDER BY pos), item_id, detected, edited
		FROM apps WHERE kind='bookmark'`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM apps WHERE kind='bookmark'`); err != nil {
		return err
	}
	return tx.Commit()
}

func copyFirst(db *sql.DB, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	final := filepath.Join(dir, UpgradeCopy)
	if _, err := os.Stat(final); err == nil {
		return nil // an earlier try got this far
	}
	tmp := final + ".tmp"
	os.Remove(tmp)
	if err := (&Store{db: db}).Backup(tmp); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, final)
}

// oldTiles gives every entry an id of its own; the old list did not enforce that.
func oldTiles(list []json.RawMessage) []Tile {
	ids := make([]int, len(list))
	top := 0
	for i, raw := range list {
		var x struct{ ID int }
		json.Unmarshal(raw, &x)
		ids[i] = x.ID
		top = max(top, x.ID)
	}
	seen := map[int]bool{}
	var out []Tile
	for i, raw := range list {
		if ids[i] <= 0 || seen[ids[i]] {
			top++
			ids[i] = top
		}
		seen[ids[i]] = true
		out = append(out, Tile{ID: ids[i], Edited: string(raw)})
	}
	return out
}

// Tile is one app or link. Detected is set for a tile Lighthouse made itself; Edited holds what the
// owner chose (all of it, for a tile they added).
type Tile struct {
	ID               int
	Item             int64
	Detected, Edited string
}

func (s *Store) Tiles(kind string) ([]Tile, error) {
	rows, err := s.db.Query(`SELECT id,item_id,detected,edited FROM apps WHERE kind=? ORDER BY pos`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Tile
	for rows.Next() {
		var t Tile
		if err := rows.Scan(&t.ID, &t.Item, &t.Detected, &t.Edited); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SaveTiles replaces all tiles of a kind, in this order.
func (s *Store) SaveTiles(kind string, ts []Tile) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeTiles(tx, kind, ts); err != nil {
		return err
	}
	return tx.Commit()
}

// NewTileID is the number for the next tile.
func (s *Store) NewTileID() (n int) {
	s.db.QueryRow(`SELECT ` + newID("apps")).Scan(&n)
	return
}

func writeTiles(tx *sql.Tx, kind string, ts []Tile) error {
	if _, err := tx.Exec(`DELETE FROM apps WHERE kind=?`, kind); err != nil {
		return err
	}
	for i, t := range ts {
		if _, err := tx.Exec(`INSERT INTO apps(kind,id,pos,item_id,detected,edited) VALUES(?,?,?,?,?,?)`, kind, t.ID, i, t.Item, t.Detected, t.Edited); err != nil {
			return err
		}
	}
	return nil
}

// ItemInfo is what a check reported.
type ItemInfo struct {
	Name  string   `json:"name"`
	Group string   `json:"group,omitempty"`
	State string   `json:"state,omitempty"`
	Image string   `json:"image,omitempty"`
	Links []string `json:"links,omitempty"`
	URL   string   `json:"url,omitempty"`   // the link that answered as a web page
	Blind bool     `json:"blind,omitempty"` // the url is a guess: Lighthouse cannot reach it, see checks.WebPage
	Tries int      `json:"tries,omitempty"` // how often the links were asked
	Addrs []string `json:"addrs,omitempty"` // the IP addresses of a VM or LXC

	Version   string   `json:"version,omitempty"`
	Waiting   []string `json:"waiting,omitempty"`
	Patched   int64    `json:"patched,omitempty"` // unix time of the last update that was detected
	PatchedBy string   `json:"patched_by,omitempty"`
}

type Item struct {
	ID, TargetID       int64
	Kind, Project, Key string
	Detected           ItemInfo
	Edited             map[string]string // name, group, url and logo: only what differs from the detected value
	Missing            bool
	Tile               int // 1 has a tile, -1 the owner does not want one, 0 not decided
}

func (i Item) pick(k, detected string) string {
	if v, ok := i.Edited[k]; ok {
		return v
	}
	return detected
}

func (i Item) Name() string  { return i.pick("name", i.Detected.Name) }
func (i Item) Group() string { return i.pick("group", i.Detected.Group) }
func (i Item) URL() string   { return i.pick("url", i.Detected.URL) }

// Logo is the picture the owner chose for it, 0 for none.
func (i Item) Logo() int64 {
	n, _ := strconv.ParseInt(i.Edited["logo"], 10, 64)
	return n
}

const itemCols = `id,target_id,kind,project,key,detected,edited,missing,tile`

func scanItem(sc interface{ Scan(...any) error }) (Item, error) {
	i := Item{Edited: map[string]string{}}
	var d, e string
	if err := sc.Scan(&i.ID, &i.TargetID, &i.Kind, &i.Project, &i.Key, &d, &e, &i.Missing, &i.Tile); err != nil {
		return i, err
	}
	json.Unmarshal([]byte(d), &i.Detected)
	json.Unmarshal([]byte(e), &i.Edited)
	return i, nil
}

// Items lists the items of one system, or of all with target 0.
func (s *Store) Items(target int64) ([]Item, error) {
	rows, err := s.db.Query(`SELECT `+itemCols+` FROM items WHERE ?=0 OR target_id=? ORDER BY target_id, key, id`, target, target)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		i, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *Store) Item(id int64) (Item, error) {
	return scanItem(s.db.QueryRow(`SELECT `+itemCols+` FROM items WHERE id=?`, id))
}

// SyncItems stores what a check of a system found: new items are added, known ones refreshed (their edits
// stay), and when the listing is complete the ones not in it are marked missing. An item is the same one when its name and
// its Compose project are, whatever its id in Docker.
func (s *Store) SyncItems(target int64, found []checks.Found, all bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var alive int // the system may have been removed while its check ran
	if err := tx.QueryRow(`SELECT count(*) FROM targets WHERE id=?`, target).Scan(&alive); err != nil || alive == 0 {
		return err
	}
	if all {
		if _, err := tx.Exec(`UPDATE items SET missing=1 WHERE target_id=? AND kind<>'host'`, target); err != nil {
			return err
		}
	}
	for _, f := range found {
		info := ItemInfo{Name: f.Name, Group: cmp.Or(f.Group, f.Project), State: f.State, Image: f.Image, Links: f.Links, Addrs: f.Addrs, Version: f.Version, Waiting: f.Waiting}
		var prev string
		if err := tx.QueryRow(`SELECT detected FROM items WHERE target_id=? AND kind=? AND project=? AND key=?`, target, f.Kind, f.Project, f.Key).Scan(&prev); err == nil {
			var p ItemInfo
			json.Unmarshal([]byte(prev), &p)
			if slices.ContainsFunc(f.Links, func(l string) bool { return sameHostPort(l, p.URL) }) {
				info.URL, info.Blind = p.URL, p.Blind
			}
			if p.Image == f.Image && slices.Equal(p.Links, f.Links) {
				info.Tries = p.Tries
			}
			if len(f.Addrs) == 0 { // a guest that is off keeps the addresses it had
				info.Addrs = p.Addrs
			}
			info.Patched, info.PatchedBy = p.Patched, p.PatchedBy
			// shortcut: an update skipped in Home Assistant also stops waiting, so it counts as installed
			gone := slices.ContainsFunc(p.Waiting, func(w string) bool { return !slices.Contains(f.Waiting, w) })
			if gone || (p.Version != "" && f.Version != "" && p.Version != f.Version) {
				info.Patched, info.PatchedBy = time.Now().Unix(), "seen by a check: the version had changed since the check before"
			}
		} else if err != sql.ErrNoRows {
			return err
		}
		if !f.Patched.IsZero() {
			info.Patched, info.PatchedBy = f.Patched.Unix(), "from the machine's package history"
		}
		if info.Patched == 0 && !f.Created.IsZero() { // an update always creates a container again
			info.Patched, info.PatchedBy = f.Created.Unix(), "the container was created then, and no newer image was seen on it since"
		}
		b, _ := json.Marshal(info)
		if _, err := tx.Exec(`INSERT INTO items(target_id,kind,project,key,detected) VALUES(?,?,?,?,?)
			ON CONFLICT(target_id,kind,project,key) DO UPDATE SET detected=excluded.detected, missing=0`, target, f.Kind, f.Project, f.Key, string(b)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// sameHostPort ignores the scheme: a port that turned out to speak TLS is kept as https.
func sameHostPort(a, b string) bool {
	_, x, ok := strings.Cut(a, "://")
	_, y, ok2 := strings.Cut(b, "://")
	return ok && ok2 && x == y
}

// SetItemURL records which of the links is its web page ("" for none this time), and whether it was seen to answer.
func (s *Store) SetItemURL(id int64, url string, seen bool) error {
	_, err := s.db.Exec(`UPDATE items SET detected=json_set(detected,'$.url',?,'$.blind',json(iif(?,'true','false')),'$.tries',coalesce(json_extract(detected,'$.tries'),0)+1) WHERE id=?`, url, url != "" && !seen, id)
	return err
}

func (s *Store) SetItemTile(id int64, tile int) error {
	_, err := s.db.Exec(`UPDATE items SET tile=? WHERE id=?`, tile, id)
	return err
}

// EditItem changes the values given. One that equals the detected value goes back to following it.
func (s *Store) EditItem(id int64, vals map[string]string) error {
	i, err := s.Item(id)
	if err != nil {
		return err
	}
	det := map[string]string{"name": i.Detected.Name, "group": i.Detected.Group, "url": i.Detected.URL, "logo": ""}
	for k, v := range vals {
		if d, ok := det[k]; !ok {
			return fmt.Errorf("unknown detail %q", k)
		} else if v == d {
			delete(i.Edited, k)
		} else {
			i.Edited[k] = v
		}
	}
	b, _ := json.Marshal(i.Edited)
	_, err = s.db.Exec(`UPDATE items SET edited=? WHERE id=?`, string(b), id)
	return err
}

// DeleteItem forgets an item and the tile Lighthouse made for it.
func (s *Store) DeleteItem(id int64) error { return s.dropItemsWhere(`id=?`, id) }

func (s *Store) dropItems(target int64) error {
	if err := s.SetSetting("ask_tiles:"+strconv.FormatInt(target, 10), ""); err != nil { // the id can be used again
		return err
	}
	if err := s.SetSetting("runs_on:"+strconv.FormatInt(target, 10), ""); err != nil {
		return err
	}
	return s.dropItemsWhere(`target_id=?`, target)
}

// A tile the owner added is only unlinked: its own values are all in it.
func (s *Store) dropItemsWhere(where string, arg int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	in := ` item_id IN (SELECT id FROM items WHERE ` + where + `)`
	for _, q := range []string{`DELETE FROM apps WHERE detected<>'' AND` + in, `UPDATE apps SET item_id=0 WHERE` + in, `DELETE FROM items WHERE ` + where} {
		if _, err := tx.Exec(q, arg); err != nil {
			return err
		}
	}
	return tx.Commit()
}
