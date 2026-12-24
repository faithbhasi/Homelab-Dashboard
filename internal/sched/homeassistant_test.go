package sched

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

type haEntity struct {
	name, have, want string
	features         int
	stuck            bool // installing it never finishes
	refuse           int  // the answer to install, when it is not 200
}

// fakeHA is a made-up Home Assistant: installing makes an entity current, and Core drops the connection as its restart does.
type fakeHA struct {
	ents  map[string]*haEntity
	calls []string
	down  int // answers still to refuse while it restarts
}

func (f *fakeHA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer update-token-value" && r.Header.Get("Authorization") != "Bearer check-token-value" {
		w.WriteHeader(401)
		return
	}
	if f.down > 0 {
		f.down--
		w.WriteHeader(502)
		return
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/":
		w.Write([]byte(`{"message":"API running."}`))
	case r.Method == "GET" && r.URL.Path == "/api/states":
		var out []map[string]any
		for id, e := range f.ents {
			st := "off"
			if e.have != e.want {
				st = "on"
			}
			out = append(out, map[string]any{"entity_id": id, "state": st, "attributes": map[string]any{"friendly_name": e.name, "installed_version": e.have, "latest_version": e.want, "supported_features": e.features}})
		}
		json.NewEncoder(w).Encode(out)
	case r.Method == "POST" && r.URL.Path == "/api/services/update/install":
		var b struct {
			Entity string `json:"entity_id"`
			Backup bool   `json:"backup"`
		}
		json.NewDecoder(r.Body).Decode(&b)
		c := b.Entity
		if b.Backup {
			c += " backup"
		}
		f.calls = append(f.calls, c)
		e := f.ents[b.Entity]
		if e.refuse != 0 {
			w.WriteHeader(e.refuse)
			w.Write([]byte(`{"message":"no"}`))
			return
		}
		if !e.stuck {
			e.have = e.want
		}
		if strings.Contains(b.Entity, "core") {
			f.down = 3
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
			return
		}
		w.Write([]byte("[]"))
	default:
		w.WriteHeader(404)
	}
}

func haSetup(t *testing.T) (*uenv, *fakeHA, *store.Target) {
	u := scheduledEnv(t)
	f := &fakeHA{ents: map[string]*haEntity{
		"update.home_assistant_operating_system_update": {name: "Home Assistant Operating System Update", have: "16.0", want: "16.1", features: 1},
		"update.home_assistant_core_update":             {name: "Home Assistant Core Update", have: "2026.11.1", want: "2026.12.2", features: 1 | 8},
		"update.mosquitto_update":                       {name: "Mosquitto Update", have: "6.4", want: "6.5", features: 1 | 8},
		"update.old_thing":                              {name: "Old thing", have: "1", want: "2"},
	}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	haPoll, haIdle = time.Millisecond, 50*time.Millisecond
	id, _ := u.st.CreateTarget("Home", "homeassistant", map[string]string{"url": srv.URL, "mode": "scheduled", "win_on": "1", "win_found": "1", "win_os": "1"})
	u.tid = id
	u.saveToken("update-token-value")
	tg, _ := u.st.Target(id)
	u.st.SetTargetSecret(id, u.s.Box.Seal([]byte("check-token-value"), tg.AAD()))
	tg, _ = u.st.Target(id)
	return u, f, tg
}

func (u *uenv) saveToken(v string) {
	u.st.SetCred(SSHCredKey(u.tid), u.s.Box.Seal(EncodeCred(patch.Cred{User: HATokenUser, Password: []byte(v)}), store.CredAAD(SSHCredKey(u.tid))))
}

var haPending = []string{"Home Assistant Operating System Update 16.0 -> 16.1", "Home Assistant Core Update 2026.11.1 -> 2026.12.2", "Mosquitto Update 6.4 -> 6.5", "Old thing 1 -> 2"}

func TestHomeAssistantUpdatesItselfInASafeOrder(t *testing.T) {
	u, f, _ := haSetup(t)
	js := u.found(t, false, haPending...)
	if len(js) != 1 {
		t.Fatalf("%+v", js)
	}
	u.s.Tick(context.Background())
	j, _ := u.st.Job(js[0].ID)
	if j.State != jobs.Done {
		t.Fatalf("%s: %s", j.State, j.LastMsg)
	}
	want := "update.mosquitto_update backup|update.home_assistant_core_update backup|update.home_assistant_operating_system_update"
	if got := strings.Join(f.calls, "|"); got != want {
		t.Fatalf("add-ons first, Core after them, the operating system last, with a backup where it can make one:\n%s", got)
	}
	ls, _ := u.st.JobLog(j.ID, 0)
	all := ""
	for _, l := range ls {
		all += l.Line + "\n"
	}
	if strings.Contains(all, "token-value") || !strings.Contains(all, "Old thing") {
		t.Fatalf("the log names what is left out and never the token:\n%s", all)
	}
	if len(u.dialed) != 0 {
		t.Fatal("no SSH is used")
	}
}

func (u *uenv) haJob(t *testing.T, items ...string) *jobs.Job {
	tg, _ := u.st.Target(u.tid)
	p, _ := PlanSystem(tg, "", "", items)
	j := &jobs.Job{Name: "Update Home", Kind: jobs.KindOS, TargetID: u.tid, Action: "update", Subject: "Home", Label: "Update Home", Trust: tg.Mode(), State: jobs.Preview, When: jobs.When{Mode: jobs.ModeNow}, Params: p}
	if err := u.st.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	u.s.Engine.Run(context.Background(), j.ID, "faith")
	j, _ = u.st.Job(j.ID)
	return j
}

func TestHomeAssistantInstallsOnlyWhatWasShown(t *testing.T) {
	u, f, _ := haSetup(t)
	if j := u.haJob(t, "Mosquitto Update 6.4 -> 6.5"); j.State != jobs.Done || strings.Join(f.calls, "|") != "update.mosquitto_update backup" {
		t.Fatalf("%s %s %v", j.State, j.LastMsg, f.calls)
	}
	f.calls = nil
	if j := u.haJob(t, "Home Assistant Core Update 2026.11.1 -> 2026.12.1"); j.State != jobs.Failed || len(f.calls) != 0 {
		t.Fatalf("another version than the one shown must not be installed: %s %v", j.State, f.calls)
	}
}

func TestHomeAssistantFailuresAreSaidAndStopTheRest(t *testing.T) {
	u, f, _ := haSetup(t)
	f.ents["update.mosquitto_update"].refuse = 500
	if j := u.haJob(t, haPending...); j.State != jobs.Failed || len(f.calls) != 1 || !strings.Contains(j.LastMsg, "Mosquitto") {
		t.Fatalf("%s %q %v", j.State, j.LastMsg, f.calls)
	}
	f.calls, f.ents["update.mosquitto_update"].refuse, f.ents["update.mosquitto_update"].stuck = nil, 0, true
	if j := u.haJob(t, haPending...); j.State != jobs.Failed || len(f.calls) != 1 {
		t.Fatalf("still offered after the install: %s %q", j.State, j.LastMsg)
	}
	u.saveToken("wrong")
	if j := u.haJob(t, haPending...); j.State != jobs.Failed || !strings.Contains(j.LastMsg, "token") {
		t.Fatalf("%s %q", j.State, j.LastMsg)
	}
}

// The owner may save the token of the checks as the update token too.
func TestTheCheckTokenInstallsOnceItIsTheUpdateToken(t *testing.T) {
	u, f, _ := haSetup(t)
	u.saveToken("check-token-value")
	if j := u.haJob(t, haPending...); j.State != jobs.Done || len(f.calls) == 0 {
		t.Fatalf("%s %q %v", j.State, j.LastMsg, f.calls)
	}
}

func TestANewCertificateForgetsTheUpdateToken(t *testing.T) {
	u, _, tg := haSetup(t)
	tg.Config["tls_pin"] = strings.Repeat("ab", 32)
	u.st.UpdateTarget(tg.ID, tg.Name, tg.Config)
	if u.st.Cred(SSHCredKey(tg.ID)) != "" {
		t.Fatal("a token must not go to a server it was not given for")
	}
}

func TestAnOldSSHLoginIsNeverSentToHomeAssistant(t *testing.T) {
	u, f, tg := haSetup(t)
	_, err := u.s.Connect(context.Background(), tg, patch.Cred{User: "lighthouse", Password: []byte("update-token-value")})
	if err == nil {
		t.Fatal("a password saved for SSH is not a token")
	}
	u.st.SetCred(SSHCredKey(u.tid), u.s.Box.Seal(EncodeCred(patch.Cred{User: "lighthouse", Password: []byte("update-token-value")}), store.CredAAD(SSHCredKey(u.tid))))
	if j := u.haJob(t, haPending...); j.State != jobs.Failed || len(f.calls) != 0 {
		t.Fatalf("%s %v", j.State, f.calls)
	}
}

func TestAWeekWithoutUpdatesIsNotAFailure(t *testing.T) {
	u, f, _ := haSetup(t)
	if j := u.haJob(t); j.State != jobs.Done || len(f.calls) != 3 {
		t.Fatalf("no list means everything that waits: %s %q %v", j.State, j.LastMsg, f.calls)
	}
	f.calls = nil
	if j := u.haJob(t); j.State != jobs.Done || len(f.calls) != 0 {
		t.Fatalf("%s %q %v", j.State, j.LastMsg, f.calls)
	}
}
