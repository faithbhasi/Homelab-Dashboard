package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

func found(key, project string, links ...string) checks.Found {
	return checks.Found{Kind: "container", Key: key, Name: key, Project: project, State: "running", Image: key + ":1", Links: links}
}

func item(t *testing.T, s *Store, tid int64, key string) Item {
	t.Helper()
	its, err := s.Items(tid)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range its {
		if i.Key == key {
			return i
		}
	}
	t.Fatalf("no item %s in %+v", key, its)
	return Item{}
}

func TestItemsKeepEditsAcrossChecks(t *testing.T) {
	s := open(t)
	tid, _ := s.CreateTarget("VM", "docker", nil)
	s.SyncItems(tid, []checks.Found{found("plex", "media", "http://192.0.2.20:32400"), found("db", "media")}, true)
	p := item(t, s, tid, "plex")
	if p.Name() != "plex" || p.Group() != "media" || p.Detected.Image != "plex:1" {
		t.Fatalf("detected: %+v", p)
	}
	s.SetItemURL(p.ID, "http://192.0.2.20:32400") // the port that answered
	if err := s.EditItem(p.ID, map[string]string{"name": "Films", "group": "media", "url": "http://films.example"}); err != nil {
		t.Fatal(err)
	}
	p = item(t, s, tid, "plex")
	if _, edited := p.Edited["group"]; edited {
		t.Error("a value equal to the detected one is not an edit")
	}
	// recreated in the same project, on another port
	s.SyncItems(tid, []checks.Found{found("plex", "media", "http://192.0.2.20:9999")}, true)
	p2 := item(t, s, tid, "plex")
	if p2.ID != p.ID || p2.Name() != "Films" || p2.URL() != "http://films.example" {
		t.Errorf("edits must survive: %+v", p2)
	}
	if !item(t, s, tid, "db").Missing || p2.Missing {
		t.Error("only the container that is gone is missing")
	}
	s.SyncItems(tid, []checks.Found{found("db", "media")}, true)
	if item(t, s, tid, "db").Missing {
		t.Error("a container that is back is not missing")
	}
	s.EditItem(p.ID, map[string]string{"name": "plex"})
	if item(t, s, tid, "plex").Name() != "plex" || item(t, s, tid, "plex").URL() != "http://films.example" {
		t.Error("going back to the detected name must leave the other edits alone")
	}
	// the same name in another project is another container
	s.SyncItems(tid, []checks.Found{found("plex", "other")}, true)
	if its, _ := s.Items(tid); len(its) != 3 {
		t.Errorf("want 3 items, got %d", len(its))
	}
	s.DeleteTarget(tid)
	if its, _ := s.Items(tid); len(its) != 0 {
		t.Error("the items go with their system")
	}
}

// oldDB writes a database the way the version before the items table left it.
func oldDB(t *testing.T) string {
	dir := t.TempDir()
	p := filepath.Join(dir, "updmon.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := s.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy:2375"})
	s.SetTargetSecret(tid, "sealed-secret")
	s.SetCred("ssh:1", "sealed-login")
	s.db.Exec(`INSERT INTO logos(name,mime,data,created) VALUES('l','image/png',x'00',1)`)
	s.SetSetting("apps", `[{"id":3,"name":"Plex","url":"http://x","logo":1,"system":1,"container":"plex"},{"id":1,"name":"Wiki","url":"http://y","check":true},{"id":3,"name":"Twin","url":"http://z"}]`)
	s.SetSetting("bookmarks", `[{"id":7,"name":"Docs","url":"http://d","group":"Work"}]`)
	for _, q := range []string{`DROP TABLE items`, `DROP TABLE apps`} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	return p
}

func TestUpgradeKeepsEverythingAndCopiesFirst(t *testing.T) {
	p := oldDB(t)
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	apps, _ := s.Tiles("app")
	marks, _ := s.Tiles("bookmark")
	if len(apps) != 4 || len(marks) != 0 || apps[0].ID != 3 || apps[1].ID != 1 || apps[2].ID != 4 || apps[3].ID != 5 {
		t.Fatalf("apps %+v, bookmarks %+v", apps, marks)
	}
	if apps[3].Edited != `{"id":7,"name":"Docs","url":"http://d","group":"Work"}` {
		t.Errorf("a bookmark becomes an app and keeps its name, address and group: %s", apps[3].Edited)
	}
	if apps[0].Edited != `{"id":3,"name":"Plex","url":"http://x","logo":1,"system":1,"container":"plex"}` {
		t.Errorf("the app must be kept as it was: %s", apps[0].Edited)
	}
	if tg, _ := s.Target(1); tg == nil || tg.SecretSealed != "sealed-secret" {
		t.Error("check credential lost")
	}
	if s.Cred("ssh:1") != "sealed-login" {
		t.Error("update login lost")
	}
	if s.Setting("ask_tiles:1", "") != "1" {
		t.Error("a system from before the upgrade is asked about, not given tiles")
	}
	cp := filepath.Join(filepath.Dir(p), "backups", UpgradeCopy)
	fi, err := os.Stat(cp)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("no private copy was taken: %v", err)
	}
	db, _ := sql.Open("sqlite", cp)
	defer db.Close()
	var n int
	db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name IN ('items','apps')`).Scan(&n)
	var v string
	db.QueryRow(`SELECT v FROM settings WHERE k='apps'`).Scan(&v)
	if n != 0 || v == "" {
		t.Error("the copy must be of the database before the change")
	}
	s.Close()
	if s, err = Open(p); err != nil { // a second start changes nothing
		t.Fatal(err)
	}
	if a, _ := s.Tiles("app"); len(a) != 4 {
		t.Errorf("second start: %d apps", len(a))
	}
}

func TestNewDatabaseNeedsNoCopy(t *testing.T) {
	p := filepath.Join(t.TempDir(), "updmon.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := os.Stat(filepath.Join(filepath.Dir(p), "backups")); err == nil {
		t.Error("nothing to copy in a new database")
	}
}

func TestUpgradeStopsWithoutACopy(t *testing.T) {
	p := oldDB(t)
	os.WriteFile(filepath.Join(filepath.Dir(p), "backups"), []byte("in the way"), 0o600)
	if _, err := Open(p); err == nil {
		t.Fatal("without a copy nothing may be changed")
	}
	db, _ := sql.Open("sqlite", p)
	defer db.Close()
	var n int
	db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name IN ('items','apps')`).Scan(&n)
	if n != 0 {
		t.Error("the database was changed anyway")
	}
}

// A database that already had the two tables keeps bookmarks apart from apps until this version opens it.
func TestBookmarksJoinTheAppsWithoutLosingAny(t *testing.T) {
	p := filepath.Join(t.TempDir(), "updmon.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	s.SaveTiles("app", []Tile{{ID: 9, Item: 2, Detected: `{"name":"a"}`, Edited: "{}"}, {ID: 2, Edited: `{"name":"b"}`}})
	s.SaveTiles("bookmark", []Tile{{ID: 9, Edited: `{"name":"c"}`}, {ID: 1, Edited: `{"name":"d"}`}})
	s.Close()
	for range 2 {
		if s, err = Open(p); err != nil {
			t.Fatal(err)
		}
		a, _ := s.Tiles("app")
		if len(a) != 4 || a[0].ID != 9 || a[0].Item != 2 || a[0].Detected == "" || a[1].ID != 2 || a[2].ID != 10 || a[2].Edited != `{"name":"c"}` || a[3].ID != 11 || a[3].Edited != `{"name":"d"}` {
			t.Fatalf("tiles after the merge: %+v", a)
		}
		if m, _ := s.Tiles("bookmark"); len(m) != 0 {
			t.Fatalf("bookmarks left: %+v", m)
		}
		s.Close()
	}
}
