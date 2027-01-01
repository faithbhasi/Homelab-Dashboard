// Package store is the SQLite persistence layer (pure Go, no cgo).
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/faithbhasi/lighthouse/internal/checks"
)

type Store struct {
	// OnForget is told, after the change is saved, that a system moved and which of its credentials were
	// erased for it: "login", "check" or both.
	OnForget func(old *Target, what string)
	// Sign, when set, signs every backup file made, so a changed one can be told apart when it is restored.
	Sign func(path string) error
	// OnAudit is told of every new entry of the audit log. It must not wait for anything.
	OnAudit func(AuditRow)
	db      *sql.DB

	logMu   sync.Mutex
	logWake chan struct{} // closed and replaced each time a job log line is added, so streams wake at once
}

const schema = `
CREATE TABLE IF NOT EXISTS settings(k TEXT PRIMARY KEY, v TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS users(
  id INTEGER PRIMARY KEY, name TEXT UNIQUE NOT NULL,
  salt BLOB NOT NULL, hash BLOB NOT NULL, mem_kib INTEGER NOT NULL, iters INTEGER NOT NULL,
  totp_sealed TEXT NOT NULL DEFAULT '', totp_confirmed INTEGER NOT NULL DEFAULT 0, totp_step INTEGER NOT NULL DEFAULT 0,
  backup_json TEXT NOT NULL DEFAULT '[]', second TEXT NOT NULL DEFAULT 'totp', created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS sessions(
  id TEXT PRIMARY KEY, user_id INTEGER NOT NULL, stage TEXT NOT NULL, csrf TEXT NOT NULL,
  expires INTEGER NOT NULL, created INTEGER NOT NULL, extra TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS targets(
  id INTEGER PRIMARY KEY, name TEXT UNIQUE NOT NULL, kind TEXT NOT NULL, config TEXT NOT NULL,
  secret_sealed TEXT NOT NULL DEFAULT '', patch_enabled INTEGER NOT NULL DEFAULT 0, created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS results(
  target_id INTEGER PRIMARY KEY, checked INTEGER NOT NULL, ok INTEGER NOT NULL, err TEXT NOT NULL DEFAULT '',
  installed TEXT NOT NULL DEFAULT '', available TEXT NOT NULL DEFAULT '',
  pending TEXT NOT NULL DEFAULT '[]', notes TEXT NOT NULL DEFAULT '[]', resources TEXT NOT NULL DEFAULT '[]');
CREATE TABLE IF NOT EXISTS history(
  day TEXT NOT NULL, target_id INTEGER NOT NULL, pending INTEGER NOT NULL, available TEXT NOT NULL DEFAULT '', ok INTEGER NOT NULL,
  PRIMARY KEY(day, target_id));
CREATE TABLE IF NOT EXISTS seen(target_id INTEGER NOT NULL, item TEXT NOT NULL, first INTEGER NOT NULL, PRIMARY KEY(target_id, item));
CREATE TABLE IF NOT EXISTS channels(id INTEGER PRIMARY KEY, name TEXT NOT NULL, url_sealed TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS audit(id INTEGER PRIMARY KEY, ts INTEGER NOT NULL, actor TEXT NOT NULL, action TEXT NOT NULL, detail TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS runs(
  id INTEGER PRIMARY KEY, kind TEXT NOT NULL, state TEXT NOT NULL, plan TEXT NOT NULL DEFAULT '{}',
  log TEXT NOT NULL DEFAULT '[]', started INTEGER NOT NULL, finished INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS tasks(
  id INTEGER PRIMARY KEY, name TEXT NOT NULL, kind TEXT NOT NULL, target_id INTEGER NOT NULL,
  node TEXT NOT NULL DEFAULT '', ctype TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL, label TEXT NOT NULL DEFAULT '',
  action TEXT NOT NULL, days INTEGER NOT NULL, at TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1,
  next_run INTEGER NOT NULL DEFAULT 0, last_run INTEGER NOT NULL DEFAULT 0, last_ok INTEGER NOT NULL DEFAULT 0,
  last_msg TEXT NOT NULL DEFAULT '', created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS samples(
  target_id INTEGER NOT NULL, name TEXT NOT NULL, ts INTEGER NOT NULL, cpu INTEGER NOT NULL, mem INTEGER NOT NULL, disk INTEGER NOT NULL,
  PRIMARY KEY(target_id, name, ts));
CREATE TABLE IF NOT EXISTS scripts(id INTEGER PRIMARY KEY, name TEXT UNIQUE NOT NULL, body TEXT NOT NULL, created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS script_runs(
  id INTEGER PRIMARY KEY, script_id INTEGER NOT NULL, target_id INTEGER NOT NULL, target_name TEXT NOT NULL, actor TEXT NOT NULL,
  state TEXT NOT NULL, output TEXT NOT NULL DEFAULT '', started INTEGER NOT NULL, finished INTEGER NOT NULL DEFAULT 0);
`

func Open(path string) (*Store, error) {
	// Private from the start: SQLite gives its side files the same mode. A failure here shows up again below.
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600); err == nil {
		f.Close()
	}
	for _, side := range []string{"", "-wal", "-shm"} {
		os.Chmod(path+side, 0o600)
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=temp_store(2)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)                          // tiny app; one connection avoids lock contention
	if err := migrateItems(db, path); err != nil { // first: it copies the database before anything is changed
		db.Close()
		return nil, err
	}
	if err := foldBookmarks(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("move the bookmarks: %w", err)
	}
	if _, err := db.Exec(schema); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	// later additions to existing databases; a duplicate-column error just means it is already there
	if _, err := db.Exec(`ALTER TABLE tasks ADD COLUMN cred_sealed TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE targets ADD COLUMN secret_changed INTEGER NOT NULL DEFAULT 0`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE results ADD COLUMN live_checked INTEGER NOT NULL DEFAULT 0`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE logos ADD COLUMN hash TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(err.Error(), "duplicate column") && !strings.Contains(err.Error(), "no such table") {
		return nil, err
	}
	if _, err := db.Exec(logoSchema); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if _, err := db.Exec(jobSchema); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE jobs ADD COLUMN target_kind TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE audit ADD COLUMN info TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS audit_ts ON audit(ts)`); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if err := migrateSessions(db); err != nil {
		return nil, fmt.Errorf("migrate sessions: %w", err)
	}
	for _, table := range []string{"targets", "scripts", "channels", "apps"} {
		if _, err := db.Exec(`CREATE TRIGGER IF NOT EXISTS last_id_` + table + ` AFTER DELETE ON ` + table + ` BEGIN
INSERT INTO settings(k,v) VALUES('last_id:` + table + `', OLD.id) ON CONFLICT(k) DO UPDATE SET v=OLD.id WHERE CAST(v AS INTEGER) < OLD.id; END`); err != nil {
			return nil, fmt.Errorf("migrate: %w", err)
		}
	}
	st := &Store{db: db}
	if err := st.migrateLegacy(); err != nil {
		return nil, fmt.Errorf("migrate jobs: %w", err)
	}
	return st, nil
}

// newID is the SQL for a number that no row of the table ever had. A browser tab that is still open names things by their
// number, so one that was removed must not become something else.
func newID(table string) string {
	return `(SELECT max(ifnull(max(id),0), ifnull((SELECT CAST(v AS INTEGER) FROM settings WHERE k='last_id:` + table + `'),0))+1 FROM ` + table + `)`
}

func (s *Store) Close() error { return s.db.Close() }

func ts(t time.Time) int64 { return t.Unix() }

// ---- settings

func (s *Store) Setting(k, def string) string {
	var v string
	if err := s.db.QueryRow(`SELECT v FROM settings WHERE k=?`, k).Scan(&v); err != nil {
		return def
	}
	return v
}

func (s *Store) SetSetting(k, v string) error {
	_, err := s.db.Exec(`INSERT INTO settings(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, k, v)
	return err
}

// ---- users

type User struct {
	ID            int64
	Name          string
	Salt, Hash    []byte
	MemKiB, Iters uint32
	TOTPSealed    string
	TOTPConfirmed bool
	TOTPStep      int64
	BackupHashes  []string // hex sha256 of unused backup codes
	Second        string   // "totp" or "push"
	Created       time.Time
}

func (s *Store) CountUsers() (n int) {
	s.db.QueryRow(`SELECT count(*) FROM users`).Scan(&n)
	return
}

func (s *Store) CreateUser(u *User) error {
	r, err := s.db.Exec(`INSERT INTO users(name,salt,hash,mem_kib,iters,second,created) VALUES(?,?,?,?,?,?,?)`,
		u.Name, u.Salt, u.Hash, u.MemKiB, u.Iters, "totp", ts(time.Now()))
	if err != nil {
		return err
	}
	u.ID, _ = r.LastInsertId()
	return nil
}

const userCols = `id,name,salt,hash,mem_kib,iters,totp_sealed,totp_confirmed,totp_step,backup_json,second,created`

func scanUser(sc interface{ Scan(...any) error }) (*User, error) {
	var u User
	var bj string
	var created int64
	var conf int
	if err := sc.Scan(&u.ID, &u.Name, &u.Salt, &u.Hash, &u.MemKiB, &u.Iters, &u.TOTPSealed, &conf, &u.TOTPStep, &bj, &u.Second, &created); err != nil {
		return nil, err
	}
	u.TOTPConfirmed = conf == 1
	json.Unmarshal([]byte(bj), &u.BackupHashes)
	u.Created = time.Unix(created, 0)
	return &u, nil
}

func (s *Store) UserByName(name string) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE name=?`, name))
}

// Users is every account.
func (s *Store) Users() ([]*User, error) {
	rows, err := s.db.Query(`SELECT ` + userCols + ` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) UserByID(id int64) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE id=?`, id))
}

func (s *Store) SetUserTOTP(id int64, sealed string, confirmed bool, backupHashes []string) error {
	bj, _ := json.Marshal(backupHashes)
	c := 0
	if confirmed {
		c = 1
	}
	_, err := s.db.Exec(`UPDATE users SET totp_sealed=?, totp_confirmed=?, backup_json=? WHERE id=?`, sealed, c, string(bj), id)
	return err
}

func (s *Store) SetUserTOTPStep(id, step int64) error {
	_, err := s.db.Exec(`UPDATE users SET totp_step=? WHERE id=?`, step, id)
	return err
}

func (s *Store) SetUserBackup(id int64, hashes []string) error {
	bj, _ := json.Marshal(hashes)
	_, err := s.db.Exec(`UPDATE users SET backup_json=? WHERE id=?`, string(bj), id)
	return err
}

func (s *Store) SetUserSecond(id int64, second string) error {
	_, err := s.db.Exec(`UPDATE users SET second=? WHERE id=?`, second, id)
	return err
}

func (s *Store) SetUserPassword(id int64, salt, hash []byte, mem, iters uint32) error {
	_, err := s.db.Exec(`UPDATE users SET salt=?, hash=?, mem_kib=?, iters=? WHERE id=?`, salt, hash, mem, iters, id)
	return err
}

// ---- targets

type Target struct {
	ID           int64
	Name, Kind   string
	Config       map[string]string
	SecretSealed string
	PatchEnabled bool
	Created      time.Time
	// SecretChanged is when the stored credential was last set or rotated (zero if none or unknown).
	SecretChanged time.Time
}

func (t Target) AAD() string { return fmt.Sprintf("target:%d", t.ID) }

func scanTarget(sc interface{ Scan(...any) error }) (*Target, error) {
	var t Target
	var cfg string
	var pe int
	var created, changed int64
	if err := sc.Scan(&t.ID, &t.Name, &t.Kind, &cfg, &t.SecretSealed, &pe, &created, &changed); err != nil {
		return nil, err
	}
	t.Config = map[string]string{}
	json.Unmarshal([]byte(cfg), &t.Config)
	t.PatchEnabled = pe == 1
	t.Created = time.Unix(created, 0)
	if changed > 0 {
		t.SecretChanged = time.Unix(changed, 0)
	}
	return &t, nil
}

const targetCols = `id,name,kind,config,secret_sealed,patch_enabled,created,secret_changed`

func (s *Store) Targets() ([]*Target, error) {
	rows, err := s.db.Query(`SELECT ` + targetCols + ` FROM targets ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Target
	for rows.Next() {
		t, err := scanTarget(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) Target(id int64) (*Target, error) {
	return scanTarget(s.db.QueryRow(`SELECT `+targetCols+` FROM targets WHERE id=?`, id))
}

// CreateTarget inserts the row and returns its id. The caller seals the secret
// afterwards with SetTargetSecret, because the sealing is bound to the id.
func (s *Store) CreateTarget(name, kind string, cfg map[string]string) (int64, error) {
	cj, _ := json.Marshal(cfg)
	r, err := s.db.Exec(`INSERT INTO targets(id,name,kind,config,created) VALUES(`+newID("targets")+`,?,?,?,?)`, name, kind, string(cj), ts(time.Now()))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return 0, errors.New("a system with that name already exists")
		}
		return 0, err
	}
	return r.LastInsertId()
}

func (s *Store) UpdateTarget(id int64, name string, cfg map[string]string) error {
	_, err := s.updateTarget(id, name, cfg, nil)
	return err
}

// UpdateTargetIf is UpdateTarget for work that started earlier: it changes the row only while it is still the
// same system (same name and creation time), so a slow background job cannot overwrite a new system that was
// given the id of one that was deleted meanwhile. It reports whether the row was changed.
func (s *Store) UpdateTargetIf(old *Target, name string, cfg map[string]string) (bool, error) {
	return s.updateTarget(old.ID, name, cfg, old)
}

func moved(old, now map[string]string, keys ...string) bool {
	for _, k := range keys {
		if strings.TrimSpace(old[k]) != strings.TrimSpace(now[k]) {
			return true
		}
	}
	return false
}

// CheckMoved reports whether the change points the check credential at another machine.
func CheckMoved(old, now map[string]string) bool {
	return moved(old, now, "url", "host", "addr", "host_key", "tls_pin")
}

// updateTarget also erases what was saved for the machine the row pointed at before, in the same
// transaction: a password must never be sent to an address or key it was not given for.
func (s *Store) updateTarget(id int64, name string, cfg map[string]string, only *Target) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	was, err := scanTarget(tx.QueryRow(`SELECT `+targetCols+` FROM targets WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && only != nil && (was.Name != only.Name || ts(was.Created) != ts(only.Created))) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	check := CheckMoved(was.Config, cfg)
	login := moved(was.Config, cfg, "url", "host", "addr", "host_key", "patch_addr", "patch_host_key") ||
		was.Kind == "homeassistant" && check // its update login goes to the same address as its check
	var what []string
	if login {
		what = append(what, "login")
		if was.Config["patch_host_key"] != "" && cfg["helper"] != "" { // the other machine may not have it
			c := map[string]string{}
			for k, v := range cfg {
				c[k] = v
			}
			delete(c, "helper")
			cfg = c
		}
		if _, err := tx.Exec(`DELETE FROM creds WHERE key=?`, "ssh:"+strconv.FormatInt(id, 10)); err != nil {
			return false, err
		}
		if _, err := tx.Exec(`UPDATE jobs SET cred_sealed='' WHERE target_id=?`, id); err != nil {
			return false, err
		}
	}
	if check {
		what = append(what, "check")
		// the power token of a schedule goes to the same server as the check
		if _, err := tx.Exec(`UPDATE jobs SET cred_sealed='' WHERE target_id=? AND kind='guest'`, id); err != nil {
			return false, err
		}
		if _, err := tx.Exec(`DELETE FROM creds WHERE key=?`, "pve-snap:"+strconv.FormatInt(id, 10)); err != nil {
			return false, err
		}
		if _, err := tx.Exec(`UPDATE targets SET secret_sealed='', secret_changed=0 WHERE id=?`, id); err != nil {
			return false, err
		}
	}
	cj, _ := json.Marshal(cfg)
	if _, err := tx.Exec(`UPDATE targets SET name=?, config=? WHERE id=?`, name, string(cj), id); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if len(what) > 0 && s.OnForget != nil {
		s.OnForget(was, strings.Join(what, " "))
	}
	return true, nil
}

func (s *Store) SetTargetSecret(id int64, sealed string) error {
	_, err := s.db.Exec(`UPDATE targets SET secret_sealed=?, secret_changed=? WHERE id=?`, sealed, ts(time.Now()), id)
	return err
}

func (s *Store) SetPatchEnabled(id int64, on bool) error {
	v := 0
	if on {
		v = 1
	}
	_, err := s.db.Exec(`UPDATE targets SET patch_enabled=? WHERE id=?`, v, id)
	return err
}

func (s *Store) DeleteTarget(id int64) error {
	if err := s.dropItems(id); err != nil {
		return err
	}
	// SQLite gives the id of the last system to the next one, which must not inherit its logins
	if _, err := s.db.Exec(`DELETE FROM creds WHERE key IN (?,?)`, "ssh:"+strconv.FormatInt(id, 10), "pve-snap:"+strconv.FormatInt(id, 10)); err != nil {
		return err
	}
	for _, k := range []string{"ssh_user:", "token_id:", "auto_tried:", "os_updated:", RestartPrefix, BootPrefix} {
		if _, err := s.db.Exec(`DELETE FROM settings WHERE k=?`, k+strconv.FormatInt(id, 10)); err != nil {
			return err
		}
	}
	git := GitPrefix + strconv.FormatInt(id, 10) + ":"
	if _, err := s.db.Exec(`DELETE FROM settings WHERE substr(k,1,?)=?`, len(git), git); err != nil {
		return err
	}
	for _, q := range []string{`DELETE FROM results WHERE target_id=?`, `DELETE FROM history WHERE target_id=?`, `DELETE FROM seen WHERE target_id=?`, `DELETE FROM job_log WHERE job_id IN (SELECT id FROM jobs WHERE target_id=?)`, `DELETE FROM jobs WHERE target_id=?`, `DELETE FROM samples WHERE target_id=?`, `DELETE FROM script_runs WHERE target_id=?`, `DELETE FROM targets WHERE id=?`} {
		if _, err := s.db.Exec(q, id); err != nil {
			return err
		}
	}
	return nil
}

// ---- results

type ResultRow struct {
	TargetID       int64
	Checked        time.Time
	OK             bool
	Err            string
	Installed      string
	Available      string
	Pending, Notes []string
	Resources      []checks.Resource
	// LiveChecked is when the live status (state, CPU, memory) was last read. The update check
	// (Checked) is slower and separate.
	LiveChecked time.Time
}

// LastRead is the newer of the two times: when anything about this system was last read.
func (r *ResultRow) LastRead() time.Time {
	if r.LiveChecked.After(r.Checked) {
		return r.LiveChecked
	}
	return r.Checked
}

func (s *Store) SaveResult(id int64, r checks.Result) error {
	pj, _ := json.Marshal(r.Pending)
	nj, _ := json.Marshal(r.Notes)
	rj, _ := json.Marshal(r.Resources)
	errs, ok := "", 1
	if r.Err != nil {
		errs, ok = r.Err.Error(), 0
	}
	_, err := s.db.Exec(`INSERT INTO results(target_id,checked,ok,err,installed,available,pending,notes,resources,live_checked) VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(target_id) DO UPDATE SET checked=excluded.checked, ok=excluded.ok, err=excluded.err, installed=excluded.installed,
		available=excluded.available, pending=excluded.pending, notes=excluded.notes, resources=excluded.resources, live_checked=excluded.live_checked`,
		id, ts(r.Checked), ok, errs, r.Installed, r.Available, string(pj), string(nj), string(rj), ts(r.Checked))
	return err
}

// SaveLive stores a live-status reading: the resources and the time, and nothing else. The pending
// list and the update-check time stay as the last update check left them. A system that has never
// been checked has no row to update, so the reading is dropped.
func (s *Store) SaveLive(id int64, res []checks.Resource, at time.Time) error {
	rj, _ := json.Marshal(res)
	_, err := s.db.Exec(`UPDATE results SET resources=?, live_checked=? WHERE target_id=?`, string(rj), ts(at), id)
	return err
}

func (s *Store) Results() (map[int64]*ResultRow, error) {
	rows, err := s.db.Query(`SELECT target_id,checked,ok,err,installed,available,pending,notes,resources,live_checked FROM results`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]*ResultRow{}
	for rows.Next() {
		var r ResultRow
		var c, lc int64
		var ok int
		var pj, nj, rj string
		if err := rows.Scan(&r.TargetID, &c, &ok, &r.Err, &r.Installed, &r.Available, &pj, &nj, &rj, &lc); err != nil {
			return nil, err
		}
		r.Checked, r.OK = time.Unix(c, 0), ok == 1
		if lc > 0 {
			r.LiveChecked = time.Unix(lc, 0)
		}
		json.Unmarshal([]byte(pj), &r.Pending)
		json.Unmarshal([]byte(nj), &r.Notes)
		r.Notes = checks.NormalizeNotes(r.Notes)
		json.Unmarshal([]byte(rj), &r.Resources)
		// the table keeps every line, so they count again as soon as the container runs
		r.Pending, r.Notes = checks.Applying(r.Pending, r.Resources), checks.Applying(r.Notes, r.Resources)
		out[r.TargetID] = &r
	}
	return out, rows.Err()
}

func (s *Store) AddHistory(day string, id int64, r checks.Result) error {
	ok := 1
	if r.Err != nil {
		ok = 0
	}
	_, err := s.db.Exec(`INSERT INTO history(day,target_id,pending,available,ok) VALUES(?,?,?,?,?)
		ON CONFLICT(day,target_id) DO UPDATE SET pending=excluded.pending, available=excluded.available, ok=excluded.ok`,
		day, id, len(r.Pending), r.Available, ok)
	return err
}

type HistoryRow struct {
	Day       string
	TargetID  int64
	Pending   int
	Available string
	OK        bool
}

func (s *Store) History(limitDays int) ([]HistoryRow, error) {
	rows, err := s.db.Query(`SELECT day,target_id,pending,available,ok FROM history WHERE day >= ? ORDER BY day DESC, target_id`,
		time.Now().AddDate(0, 0, -limitDays).Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryRow
	for rows.Next() {
		var h HistoryRow
		var ok int
		if err := rows.Scan(&h.Day, &h.TargetID, &h.Pending, &h.Available, &ok); err != nil {
			return nil, err
		}
		h.OK = ok == 1
		out = append(out, h)
	}
	return out, rows.Err()
}

// EverOK reports whether this system has ever been checked successfully (within the history
// kept). The first successful check is the silent baseline; a first check that failed is not.
func (s *Store) EverOK(id int64) bool {
	var one int
	return s.db.QueryRow(`SELECT 1 FROM history WHERE target_id=? AND ok=1 LIMIT 1`, id).Scan(&one) == nil
}

// NewItems records items as seen and returns the ones not seen before.
// With forget set, items no longer pending are forgotten, so a later reappearance alerts again.
// Pass forget=false for a partial result: an item missing only because part of the check
// failed must not be announced a second time when the check works again.
func (s *Store) NewItems(id int64, items []string, forget bool) (fresh []string, err error) {
	have := map[string]bool{}
	rows, err := s.db.Query(`SELECT item FROM seen WHERE target_id=?`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var it string
		rows.Scan(&it)
		have[it] = true
	}
	rows.Close()
	cur := map[string]bool{}
	for _, it := range items {
		cur[it] = true
		if !have[it] {
			fresh = append(fresh, it)
			if _, err := s.db.Exec(`INSERT OR IGNORE INTO seen(target_id,item,first) VALUES(?,?,?)`, id, it, ts(time.Now())); err != nil {
				return nil, err
			}
		}
	}
	if forget {
		for it := range have {
			if !cur[it] {
				s.db.Exec(`DELETE FROM seen WHERE target_id=? AND item=?`, id, it)
			}
		}
	}
	return fresh, nil
}

// Unsee forgets that items were seen, so the next scan reports them as new again.
// It is used when an alert could not be delivered: an update must not be lost
// just because the notification service was down.
func (s *Store) Unsee(id int64, items []string) {
	for _, it := range items {
		s.db.Exec(`DELETE FROM seen WHERE target_id=? AND item=?`, id, it)
	}
}

// ---- alert channels

type Channel struct {
	ID        int64
	Name      string
	URLSealed string
}

func (c Channel) AAD() string { return fmt.Sprintf("channel:%d", c.ID) }

func (s *Store) Channels() ([]Channel, error) {
	rows, err := s.db.Query(`SELECT id,name,url_sealed FROM channels ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		var c Channel
		if err := rows.Scan(&c.ID, &c.Name, &c.URLSealed); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CreateChannel(name string) (int64, error) {
	r, err := s.db.Exec(`INSERT INTO channels(id,name,url_sealed) VALUES(`+newID("channels")+`,?,'')`, name)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func (s *Store) SetChannelURL(id int64, sealed string) error {
	_, err := s.db.Exec(`UPDATE channels SET url_sealed=? WHERE id=?`, sealed, id)
	return err
}

func (s *Store) DeleteChannel(id int64) error {
	_, err := s.db.Exec(`DELETE FROM channels WHERE id=?`, id)
	return err
}

// ---- audit

type AuditRow struct {
	TS                    time.Time
	Actor, Action, Detail string
	Check                 *CheckRun // only for a check for updates
}

// CheckRun is what one check for updates did, for the audit log.
type CheckRun struct {
	Ms      int64      `json:"ms,omitempty"`
	State   string     `json:"state,omitempty"` // "" finished, stopped (did not finish) or skipped
	New     int        `json:"new,omitempty"`   // updates that were not known before
	Systems []CheckSys `json:"systems,omitempty"`
}

type CheckSys struct {
	Name  string `json:"name"`
	State string `json:"state,omitempty"` // skipped: the check stopped before this one
	Found int    `json:"found,omitempty"`
	Err   string `json:"err,omitempty"`
}

func (s *Store) Audit(actor, action, detail string) { s.audit(time.Now(), actor, action, detail, "") }

// AuditAt is Audit for something that happened earlier.
func (s *Store) AuditAt(at time.Time, actor, action, detail string) {
	s.audit(at, actor, action, detail, "")
}

func (s *Store) AuditCheck(actor, detail string, c CheckRun) {
	b, _ := json.Marshal(c)
	s.audit(time.Now(), actor, "scan", detail, string(b))
}

func (s *Store) audit(at time.Time, actor, action, detail, info string) {
	s.db.Exec(`INSERT INTO audit(ts,actor,action,detail,info) VALUES(?,?,?,?,?)`, ts(at), actor, action, detail, info)
	if s.OnAudit != nil {
		a := AuditRow{TS: at, Actor: actor, Action: action, Detail: detail}
		if info != "" {
			json.Unmarshal([]byte(info), &a.Check)
		}
		s.OnAudit(a)
	}
}

// Retention: how long old rows are kept. History is shown for 30 days on its page.
const (
	HistoryDays = 30
	AuditDays   = 365 // sign-ins, and the audit log unless the owner chose another time
	RunDays     = 365
)

// Keep is how long the audit log is kept, as the owner wrote it: "6 hours", "30 days", "2 years".
type Keep struct {
	N    int
	Unit string
}

var KeepUnits = []string{"hours", "days", "years"}

func (k Keep) Time() time.Duration {
	return time.Duration(k.N) * map[string]time.Duration{"hours": time.Hour, "days": 24 * time.Hour, "years": 365 * 24 * time.Hour}[k.Unit]
}

func (k Keep) String() string { return strconv.Itoa(k.N) + " " + k.Unit }

// Valid is an hour to ten years.
func (k Keep) Valid() bool {
	return k.N > 0 && k.N <= 10*365*24 && k.Time() > 0 && k.Time() <= 10*365*24*time.Hour
}

func (s *Store) AuditKeep() Keep {
	n, unit, _ := strings.Cut(s.Setting("audit_keep", ""), " ")
	k := Keep{Unit: unit}
	if k.N, _ = strconv.Atoi(n); !k.Valid() {
		return Keep{AuditDays, "days"}
	}
	return k
}

// Prune deletes rows past their retention so the database cannot grow without bound. Runs that
// have not finished are never touched. It returns how many rows went.
func (s *Store) Prune(now time.Time) int64 {
	var n int64
	for _, q := range []struct {
		sql string
		arg any
	}{
		{`DELETE FROM samples WHERE ts < ?`, ts(now.AddDate(0, 0, -s.SampleKeepDays()))},
		{`DELETE FROM samples WHERE rowid IN (SELECT rowid FROM samples ORDER BY ts ASC LIMIT (SELECT MAX(COUNT(*)-?1,0) FROM samples))`, SampleRowCap},
		{`DELETE FROM history WHERE day < ?`, now.AddDate(0, 0, -HistoryDays).Format("2006-01-02")},
		{`DELETE FROM audit WHERE ts < ?`, ts(now.Add(-s.AuditKeep().Time()))},
		{`DELETE FROM signins WHERE ts < ?`, ts(now.AddDate(0, 0, -AuditDays))},
		{`DELETE FROM runs WHERE finished > 0 AND finished < ?`, ts(now.AddDate(0, 0, -RunDays))},
	} {
		if r, err := s.db.Exec(q.sql, q.arg); err == nil {
			if c, _ := r.RowsAffected(); c > 0 {
				n += c
			}
		}
	}
	s.PruneJobs(now)
	return n
}

func (s *Store) AuditList(n int) ([]AuditRow, error) {
	return s.auditRows(`ORDER BY id DESC LIMIT ?`, n)
}

// AuditBetween is every entry from one moment up to another, newest first.
func (s *Store) AuditBetween(from, to time.Time) ([]AuditRow, error) {
	return s.auditRows(`WHERE ts>=? AND ts<? ORDER BY ts DESC, id DESC`, ts(from), ts(to))
}

// Updates is how every job since then ended, newest first. Updates are found by their label.
func (s *Store) Updates(since time.Time) ([]AuditRow, error) {
	return s.auditRows(`WHERE ts>=? AND action IN ('job-done','job-failed','job-rolled-back') ORDER BY ts DESC, id DESC`, ts(since))
}

// AuditAny says whether anything was written in that time.
func (s *Store) AuditAny(from, to time.Time) bool {
	var one int
	return s.db.QueryRow(`SELECT 1 FROM audit WHERE ts>=? AND ts<? LIMIT 1`, ts(from), ts(to)).Scan(&one) == nil
}

func (s *Store) auditRows(where string, args ...any) ([]AuditRow, error) {
	rows, err := s.db.Query(`SELECT ts,actor,action,detail,info FROM audit `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditRow
	for rows.Next() {
		var a AuditRow
		var t int64
		var info string
		if err := rows.Scan(&t, &a.Actor, &a.Action, &a.Detail, &info); err != nil {
			return nil, err
		}
		if info != "" && json.Unmarshal([]byte(info), &a.Check) != nil {
			a.Check = nil
		}
		a.TS = time.Unix(t, 0)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---- patch runs

type Run struct {
	ID       int64
	Kind     string // "manual" or "scheduled"
	State    string // planned, running, handed-off, done, failed, aborted, skipped
	Plan     string // JSON
	Log      string // JSON array of log lines
	Started  time.Time
	Finished time.Time
}

func (s *Store) CreateRun(kind, state, plan string) (int64, error) {
	r, err := s.db.Exec(`INSERT INTO runs(kind,state,plan,started) VALUES(?,?,?,?)`, kind, state, plan, ts(time.Now()))
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func (s *Store) UpdateRun(id int64, state, plan, log string, finished bool) error {
	f := int64(0)
	if finished {
		f = ts(time.Now())
	}
	_, err := s.db.Exec(`UPDATE runs SET state=?, plan=?, log=?, finished=? WHERE id=?`, state, plan, log, f, id)
	return err
}

func scanRun(sc interface{ Scan(...any) error }) (*Run, error) {
	var r Run
	var st, fin int64
	if err := sc.Scan(&r.ID, &r.Kind, &r.State, &r.Plan, &r.Log, &st, &fin); err != nil {
		return nil, err
	}
	r.Started = time.Unix(st, 0)
	if fin > 0 {
		r.Finished = time.Unix(fin, 0)
	}
	return &r, nil
}

func (s *Store) Run(id int64) (*Run, error) {
	return scanRun(s.db.QueryRow(`SELECT id,kind,state,plan,log,started,finished FROM runs WHERE id=?`, id))
}

func (s *Store) Runs(n int) ([]*Run, error) {
	rows, err := s.db.Query(`SELECT id,kind,state,plan,log,started,finished FROM runs ORDER BY id DESC LIMIT ?`, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RunsInState lists runs in any of the given states (used to resume after a restart).
func (s *Store) RunsInState(states ...string) ([]*Run, error) {
	all, err := s.Runs(50)
	if err != nil {
		return nil, err
	}
	var out []*Run
	for _, r := range all {
		for _, st := range states {
			if r.State == st {
				out = append(out, r)
			}
		}
	}
	return out, nil
}
