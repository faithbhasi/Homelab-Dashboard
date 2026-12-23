package store

import (
	"fmt"
	"testing"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

// A saved login belongs to one machine. When the address or a pinned key changes, it must be gone before
// anything can use it against the new address, whichever page made the change.
func TestSavedLoginsAreForgottenWhenTheMachineChanges(t *testing.T) {
	base := map[string]string{"url": "https://10.0.0.1:8006", "tls_pin": "aa", "patch_addr": "10.0.0.1", "patch_host_key": "key-1", "group": "Lab", "helper": "1"}
	for _, c := range []struct {
		name, key, val     string
		login, check, snap bool // still there afterwards
	}{
		{"the group", "group", "Other", true, true, true},
		{"the address", "url", "https://10.0.0.2:8006", false, false, false},
		{"the certificate", "tls_pin", "bb", true, false, false},
		{"the update address", "patch_addr", "10.0.0.9", false, true, true},
		{"the SSH host key", "patch_host_key", "key-2", false, true, true},
	} {
		for _, viaIf := range []bool{false, true} {
			st := open(t)
			cfg := map[string]string{}
			for k, v := range base {
				cfg[k] = v
			}
			id, _ := st.CreateTarget("pve", "proxmox", cfg)
			st.SetTargetSecret(id, "sealed")
			st.SetCred("ssh:"+strconvID(id), "sealed")
			st.SetCred("pve-snap:"+strconvID(id), "sealed")
			j := &jobs.Job{Name: "x", Kind: jobs.KindOS, TargetID: id, State: jobs.Armed, When: jobs.When{Mode: jobs.ModeNow}}
			if err := st.SaveJob(j); err != nil {
				t.Fatal(err)
			}
			st.SetTaskCred(j.ID, "sealed")
			var told []string
			st.OnForget = func(old *Target, what string) { told = append(told, old.Config["url"]+" "+what) }
			old, _ := st.Target(id)
			cfg[c.key] = c.val
			if viaIf {
				if ok, err := st.UpdateTargetIf(old, "pve", cfg); !ok || err != nil {
					t.Fatal(ok, err)
				}
			} else if err := st.UpdateTarget(id, "pve", cfg); err != nil {
				t.Fatal(err)
			}
			tg, _ := st.Target(id)
			if got := st.Cred("ssh:"+strconvID(id)) != ""; got != c.login {
				t.Errorf("%s: login kept=%v", c.name, got)
			}
			if got := st.Cred("pve-snap:"+strconvID(id)) != ""; got != c.snap {
				t.Errorf("%s: snapshot token kept=%v", c.name, got)
			}
			if got := st.TaskCred(j.ID) != ""; got != c.login {
				t.Errorf("%s: a job's login kept=%v", c.name, got)
			}
			if got := tg.SecretSealed != ""; got != c.check {
				t.Errorf("%s: check credential kept=%v", c.name, got)
			}
			if got := len(told) == 0; got != (c.login && c.check) {
				t.Errorf("%s: told %v", c.name, told)
			}
			if tg.Config["helper"] == "1" != c.login {
				t.Errorf("%s: another machine may not have the helper", c.name)
			}
		}
	}
}

func TestDeletingASystemDeletesItsLogins(t *testing.T) {
	st := open(t)
	id, _ := st.CreateTarget("vm", "docker", map[string]string{"url": "x"})
	st.SetCred("ssh:"+strconvID(id), "sealed")
	st.SetCred("pve-snap:"+strconvID(id), "sealed")
	st.DeleteTarget(id)
	if len(st.CredKeys("")) != 0 {
		t.Fatal("a login outlived its system, and its id can be given to another one")
	}
}

func strconvID(id int64) string { return fmt.Sprint(id) }
