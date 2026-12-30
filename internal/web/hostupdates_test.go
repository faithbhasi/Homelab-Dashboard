package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
)

type cmdExec func(cmd string) (string, error)

func (f cmdExec) Root(_ context.Context, cmd string) (string, error) { return f(cmd) }
func (cmdExec) Close() error                                         { return nil }

// The owner allowed this on 2026-12-30: the check of a Docker host also looks for updates of the machine itself.
func TestADockerHostTellsWhichSystemUpdatesWait(t *testing.T) {
	e := newWhenEnv(t, "manual", pinnedCfg("helper", "1"))
	e.h.askFor()
	const df = "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 9 5 4 5% /\n/dev/sda1 9 5 4 5% /\n"
	apt := "Listing...\ndocker-ce/noble 5:28.1.0 amd64 [upgradable from: 5:27.0.0]\nopenssl/noble 3.0.14 amd64 [upgradable from: 3.0.13]\n"
	var aerr, derr error
	var ran []string
	history := "1765594800\n"
	e.h.srv.Sched.Dial = func(context.Context, string, ssh.PublicKey, patch.Cred) (patch.Executor, error) {
		return cmdExec(func(c string) (string, error) {
			ran = append(ran, c)
			if strings.Contains(c, "/var/log/apt/history.log") {
				return history, nil
			}
			if strings.Contains(c, "/proc/uptime") {
				return "864000.52 3400000.10\n", nil
			}
			if strings.Contains(c, "'apt'") {
				return apt, aerr
			}
			return df, errors.New("exit 1") // Debian, and no restart waits
		}), derr
	}
	e.h.srv.Runner.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		return checks.Result{Checked: time.Now(), Pending: []string{"web: newer image behind nginx:1.27"}, Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}}}
	}
	waiting := func() string {
		t.Helper()
		if _, err := e.h.srv.Runner.ScanOne(context.Background(), "admin", e.id); err != nil {
			t.Fatal(err)
		}
		rs, _ := e.h.st.Results()
		if !rs[e.id].OK {
			t.Fatal(rs[e.id].Err)
		}
		var out []string
		for _, p := range rs[e.id].Pending {
			if !strings.Contains(p, ": ") {
				out = append(out, p)
			}
		}
		return strings.Join(out, ", ")
	}
	if got := waiting(); got != "" || len(ran) != 0 {
		t.Fatalf("signed in without a saved login: %q %v", got, ran)
	}
	e.saveLogin(t, "faith")
	ran = nil
	const both = "docker-ce 5:27.0.0 -> 5:28.1.0, openssl 3.0.13 -> 3.0.14"
	if got := waiting(); got != both {
		t.Fatalf("waiting: %q", got)
	}
	for _, c := range ran {
		if c != "'tail' '-n' '1' '/proc/uptime'" && c != "'sh' '-c' "+shq(checks.AptHistory) && c != "'df' '-Pk' '/' '/etc/debian_version' '/run/reboot-required'" && c != "'env' 'LC_ALL=C' 'apt' 'list' '--upgradable'" {
			t.Errorf("a check ran %q", c)
		}
	}

	cs, _ := e.h.srv.cards()
	host := e.h.srv.buildSystems(cs, nil)[0].Host
	if host.Patched.Unix() != 1765594800 {
		t.Errorf("last patched, from the machine itself: %v %s", host.Patched, host.PatchedBy)
	}
	if d := host.R.Uptime - 864000; d < 0 || d > 60 {
		t.Errorf("up for %d seconds", host.R.Uptime)
	}
	// the usage refresh between checks does not sign in, and must not lose it; without an answer it is not known
	e.h.st.SaveLive(e.id, []checks.Resource{{Name: "web", Type: "container", Status: "running"}}, time.Now())
	cs, _ = e.h.srv.cards()
	if up := e.h.srv.buildSystems(cs, nil)[0].Host.R.Uptime; up < 864000 {
		t.Errorf("after a usage refresh: up for %d seconds", up)
	}
	cs[0].R.OK = false
	if up := e.h.srv.buildSystems(cs, nil)[0].Host.R.Uptime; up != 0 {
		t.Errorf("a host that does not answer is up for %d seconds", up)
	}
	if host.State != "warn" || host.OSWait != 2 {
		t.Errorf("the row of the machine: %s, %d", host.State, host.OSWait)
	}
	if js := e.h.srv.updatePicks(nil); !js[0].Waiting {
		t.Errorf("not offered under New: %+v", js)
	}

	// Update all installs them too, after the containers, and lists only what belongs to each
	_, _, to := e.h.post("/updates/pending", url.Values{"csrf": {e.tok}})
	path, _, _ := strings.Cut(to, "?")
	js := batchOf(t, e.h, path)
	if count(js, jobs.KindOS) != 1 {
		t.Fatalf("no system update among %d jobs", len(js))
	}
	_, page, _ := e.h.get(to)
	if has(t, page, "openssl 3.0.13"); strings.Count(page, "openssl 3.0.13") != 1 {
		t.Error("a package is listed under a container")
	}

	// a machine that does not answer for once keeps what is known, and a list that cannot be read is no list
	derr = errors.New("dial tcp: i/o timeout")
	if got := waiting(); got != both {
		t.Errorf("forgot the updates while the machine was silent: %q", got)
	}
	derr, apt, aerr = nil, "refused\n", errors.New("exit 1")
	if got := waiting(); got != "" {
		t.Errorf("unreadable: %q", got)
	}
	_, det, _ := e.h.get("/systems/" + itoa(e.id) + "/details")
	has(t, det, "Could not read which system updates wait", "lighthouse-ssh-gate")
	apt, aerr = "Listing...\n", nil
	if got := waiting(); got != "" {
		t.Errorf("up to date: %q", got)
	}
}

func shq(s string) string { return patch.ShellLine([]string{s}) }
