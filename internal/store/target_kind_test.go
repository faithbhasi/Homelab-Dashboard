package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// A database from before the target picker has jobs without target_kind. Opening it must add the column and
// give old jobs a sensible kind.
func TestOldJobsGetATargetKindOnUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(jobSchema); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO jobs(name,kind,target_id,action,subject,ctype,state,created,updated) VALUES('c','docker',1,'restart','web','','armed',1,1)`,
		`INSERT INTO jobs(name,kind,target_id,action,subject,node,ctype,state,created,updated) VALUES('g','guest',2,'reboot','100','pve1','lxc','armed',1,1)`,
		`INSERT INTO jobs(name,kind,target_id,action,subject,state,created,updated) VALUES('s','script',3,'run','1','armed',1,1)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	st, err := Open(path)
	if err != nil {
		t.Fatalf("opening an old database: %v", err)
	}
	defer st.Close()
	want := map[string]string{"c": "container", "g": "lxc", "s": "host"}
	js, _ := st.Jobs(10)
	if len(js) != 3 {
		t.Fatalf("jobs: %d", len(js))
	}
	for _, j := range js {
		if j.TargetKind != want[j.Name] {
			t.Errorf("%s: target kind %q, want %q", j.Name, j.TargetKind, want[j.Name])
		}
	}
	// and a second open does not trip over the column that is already there
	st.Close()
	if st2, err := Open(path); err != nil {
		t.Fatal(err)
	} else {
		st2.Close()
	}
}
