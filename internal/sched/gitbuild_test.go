package sched

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/jobs"
)

const oneSHA = "1111111111111111111111111111111111111111"

func (u *uenv) builtHere(t *testing.T) {
	u.st.SaveResult(u.tid, checks.Result{Checked: time.Now(), Notes: []string{"web: web:local is " + checks.BuiltLocallyMark + " (no registry image to compare), so it is not checked"}})
}

func TestAContainerBuiltHereIsPulledFromGitAndBuiltAgain(t *testing.T) {
	u := usetup(t, jobs.TrustManual)
	u.builtHere(t)
	j := u.containerJob(t, "web")
	dc := "docker compose -p stack --project-directory /opt/stack -f /opt/stack/compose.yml "
	if want := "git -C /opt/stack pull --ff-only\n" + dc + "build --pull web\n" + dc + "up -d web"; j.P("commands") != want {
		t.Fatalf("preview commands:\n%s", j.P("commands"))
	}
	u.login(j)
	img := "sha256:" + strings.Repeat("b", 64)
	u.reply = func(cmd string) (string, error) {
		switch {
		case strings.Contains(cmd, "'up'"):
			u.ctrs = []map[string]any{composeCtr("running", "Up 3 seconds", img)}
		case strings.Contains(cmd, "'remote.origin.url'"):
			return "https://someone:s3cretvalue@github.com/example/web.git\n", nil
		case strings.Contains(cmd, "'--abbrev-ref'"):
			return "origin/main\n", nil
		case strings.Contains(cmd, "'rev-parse'"):
			return oneSHA + "\n", nil
		}
		return "", nil
	}
	if err := u.s.Engine.Run(context.Background(), j.ID, "x"); err != nil {
		t.Fatal(err)
	}
	if got, _ := u.st.Job(j.ID); got.State != jobs.Done {
		t.Fatalf("%s %s", got.State, got.LastMsg)
	}
	if g := u.s.GitBuild(u.tid, "web"); g != (GitBuild{img, "example/web", "main", oneSHA}) {
		t.Fatalf("remembered %+v", g)
	}
	ls, _ := u.st.JobLog(j.ID, 0)
	for _, l := range ls {
		if strings.Contains(l.Line, "s3cretvalue") {
			t.Fatalf("the log shows the login in the address: %s", l.Line)
		}
	}
	// a check that says "up to date" drops the note: it is still built here
	u.st.SaveResult(u.tid, checks.Result{Checked: time.Now()})
	if j := u.containerJob(t, "web"); !strings.HasPrefix(j.P("commands"), "git ") {
		t.Fatalf("forgot that it is built here: %s", j.P("commands"))
	}
	// built again by hand: what Lighthouse remembered is about another image
	u.ctrs = []map[string]any{composeCtr("running", "Up", "sha256:"+strings.Repeat("c", 64))}
	if j := u.containerJob(t, "web"); strings.HasPrefix(j.P("commands"), "git ") {
		t.Fatal("trusted a record of another image")
	}
}

func TestAFailedGitPullChangesNothingAndSaysWhy(t *testing.T) {
	for out, want := range map[string]string{
		"fatal: not a git repository (or any of the parent directories): .git":               "is not a Git folder",
		"fatal: detected dubious ownership in repository at '/opt/stack'":                    "belongs to another user",
		"error: Your local changes to the following files would be overwritten by merge:":    "was changed on the machine",
		"fatal: Not possible to fast-forward, aborting.":                                     "was changed on the machine",
		"fatal: could not read Username for 'https://github.com': No such device or address": "asks for a login",
		"sh: 1: git: not found": "Git is not installed",
	} {
		u := usetup(t, jobs.TrustManual)
		u.builtHere(t)
		j := u.containerJob(t, "web")
		u.login(j)
		u.reply = func(cmd string) (string, error) { return out, errors.New("exit status 128") }
		u.s.Engine.Run(context.Background(), j.ID, "x")
		got, _ := u.st.Job(j.ID)
		if got.State != jobs.Failed || !strings.Contains(got.LastMsg, want) || len(u.cmds) != 1 {
			t.Errorf("%s: %s %q %v", out, got.State, got.LastMsg, u.cmds)
		}
	}
}

// The words above are the ones real git prints, and a pull never touches changes made on the machine.
func TestRealGitPull(t *testing.T) {
	dir := t.TempDir()
	run := func(ok bool, argv ...string) string {
		t.Helper()
		c := exec.Command(argv[0], argv[1:]...)
		c.Env = append(os.Environ(), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com")
		out, err := c.CombinedOutput()
		if (err == nil) != ok {
			t.Fatalf("%v: %v %s", argv, err, out)
		}
		return string(out)
	}
	up, here := dir+"/up", dir+"/here"
	commit := func(text string) {
		os.WriteFile(up+"/f", []byte(text), 0o644)
		run(true, "git", "-C", up, "add", "f")
		run(true, "git", "-C", up, "commit", "-qm", "x")
	}
	run(true, "git", "init", "-qb", "main", up)
	commit("one")
	run(true, "git", "clone", "-q", up, here)
	commit("two")
	pull := []string{"git", "-C", here, "pull", "--ff-only"}
	run(true, pull...)
	if b, _ := os.ReadFile(here + "/f"); string(b) != "two" {
		t.Fatalf("not pulled: %s", b)
	}
	commit("three")
	os.WriteFile(here+"/f", []byte("mine"), 0o644)
	if msg := gitWhy(here, run(false, pull...)); !strings.Contains(msg, "was changed on the machine") {
		t.Error(msg)
	}
	if b, _ := os.ReadFile(here + "/f"); string(b) != "mine" {
		t.Fatal("a local change was lost")
	}
	os.Mkdir(dir+"/none", 0o755)
	if msg := gitWhy("x", run(false, "git", "-C", dir+"/none", "pull", "--ff-only")); !strings.Contains(msg, "is not a Git folder") {
		t.Error(msg)
	}
}

func TestGitHubRepoOf(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/example/web.git": "example/web", "https://github.com/example/web": "example/web", "https://u:p@github.com/example/web.git": "example/web",
		"git@github.com:example/web.git": "example/web", "ssh://git@github.com/example/web.git": "example/web",
		"https://gitlab.com/example/web.git": "", "https://github.com.evil.example/a/b": "", "https://evil.example/github.com/a/b": "", "https://github.com/../x": "", "https://github.com/a/b/c": "", "": "",
	} {
		if got := githubRepo(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
