package updater

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func labels(kv ...string) map[string]string {
	m := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func TestParseComposeReadsLabels(t *testing.T) {
	c, err := ParseCompose(labels(LabelProject, "immich", LabelService, "server", LabelWorkingDir, "/opt/stacks/immich", LabelConfigs, "/opt/stacks/immich/compose.yml, /opt/stacks/immich/override.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Project != "immich" || c.Service != "server" || c.WorkingDir != "/opt/stacks/immich" || len(c.ConfigFiles) != 2 || c.ConfigFiles[1] != "/opt/stacks/immich/override.yml" {
		t.Fatalf("%+v", c)
	}
	want := "docker compose -p immich --project-directory /opt/stacks/immich -f /opt/stacks/immich/compose.yml -f /opt/stacks/immich/override.yml pull server"
	if got := Shell(c.PullCommand()); got != want {
		t.Fatalf("pull:\n%s\nwant:\n%s", got, want)
	}
	if got := Shell(c.UpCommand()); !strings.HasSuffix(got, "up -d server") {
		t.Fatalf("up: %s", got)
	}
}

func TestParseComposeWithoutLabelsIsUpdateManually(t *testing.T) {
	for _, l := range []map[string]string{nil, {}, {"other": "x"}} {
		if _, err := ParseCompose(l); err != ErrNoCompose {
			t.Fatalf("%v: %v", l, err)
		}
	}
	if _, err := ParseCompose(labels(LabelProject, "p", LabelService, "web")); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("a missing project folder: %v", err)
	}
}

func TestParseComposeRefusesValuesThatCouldBeInjected(t *testing.T) {
	bad := []map[string]string{
		labels(LabelProject, "p", LabelService, "web; rm -rf /", LabelWorkingDir, "/opt/x"),
		labels(LabelProject, "p", LabelService, "-f", LabelWorkingDir, "/opt/x"),
		labels(LabelProject, "p$(id)", LabelService, "web", LabelWorkingDir, "/opt/x"),
		labels(LabelProject, "p", LabelService, "web", LabelWorkingDir, "/opt/x y"),
		labels(LabelProject, "p", LabelService, "web", LabelWorkingDir, "/opt/../etc"),
		labels(LabelProject, "p", LabelService, "web", LabelWorkingDir, "relative/dir"),
		labels(LabelProject, "p", LabelService, "web", LabelWorkingDir, "/opt/x", LabelConfigs, "/opt/x/c.yml,/tmp/$(id).yml"),
		labels(LabelProject, "p", LabelService, "web", LabelWorkingDir, "/opt/x", LabelConfigs, "relative.yml"),
	}
	for i, l := range bad {
		if _, err := ParseCompose(l); err == nil {
			t.Errorf("case %d accepted: %v", i, l)
		}
	}
}

func TestRollbackCommands(t *testing.T) {
	c, _ := ParseCompose(labels(LabelProject, "p", LabelService, "web", LabelWorkingDir, "/opt/p"))
	id := "sha256:" + strings.Repeat("c", 64)
	cmds, err := c.RollbackCommands(id, "ghcr.io/foo/web:latest")
	if err != nil {
		t.Fatal(err)
	}
	if Shell(cmds[0]) != "docker tag "+id+" ghcr.io/foo/web:latest" || !strings.Contains(Shell(cmds[1]), "up -d --force-recreate web") {
		t.Fatalf("%s", Lines(cmds))
	}
	for _, bad := range [][2]string{{"", "web:1"}, {"sha256:short", "web:1"}, {id, "-rf"}, {id, "web:1; id"}, {id, ""}} {
		if _, err := c.RollbackCommands(bad[0], bad[1]); err == nil {
			t.Errorf("accepted %q %q", bad[0], bad[1])
		}
	}
}

func TestShellQuotesForDisplay(t *testing.T) {
	if got := Shell([]string{"echo", "a b", "it's"}); got != `echo 'a b' 'it'\''s'` {
		t.Fatal(got)
	}
}

const dfOut = `Filesystem     1024-blocks     Used Available Capacity Mounted on
/dev/sda1         30000000 12000000  16000000      43% /
/dev/sdb1        100000000 90000000   1500000      98% /var/lib/docker
`

func TestDiskOK(t *testing.T) {
	fs, err := ParseDF(dfOut)
	if err != nil || len(fs) != 2 || fs[1].Mount != "/var/lib/docker" || fs[1].FreeMB != 1464 || fs[1].UsedPct != 98 {
		t.Fatalf("%+v %v", fs, err)
	}
	if _, err := DiskOK(dfOut, 1000); err != nil {
		t.Fatalf("1.4 GB free is enough for 1000 MB: %v", err)
	}
	if _, err := DiskOK(dfOut, 2048); err == nil || !strings.Contains(err.Error(), "/var/lib/docker") {
		t.Fatalf("should refuse and name the mount: %v", err)
	}
	if _, err := DiskOK("garbage", 1); err == nil {
		t.Fatal("unreadable df must fail closed")
	}
}

func TestSetupSnippetsAreSafeAndSyntacticallyValid(t *testing.T) {
	sd := Sudoers("lighthouse")
	if !strings.Contains(sd, "lighthouse ALL=(root) NOPASSWD: LIGHTHOUSE_COMPOSE, LIGHTHOUSE_OS") || strings.Contains(sd, "ALL=(ALL)") || strings.Contains(sd, "/bin/sh") || strings.Contains(sd, "apt") {
		t.Fatalf("the allowlist must name only docker compose, docker tag and the helper:\n%s", sd)
	}
	if !strings.Contains(AuthorizedKeyExample("lighthouse"), `command="/usr/local/sbin/lighthouse-ssh-gate"`) {
		t.Fatal("authorized_keys example must force the gate command")
	}
	for name, script := range map[string]string{"helper": HelperScript(), "gate": GateScript()} {
		cmd := exec.Command("sh", "-n")
		cmd.Stdin = strings.NewReader(script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s has a syntax error: %v %s", name, err, out)
		}
	}
}

// The helper must refuse everything but its own four arguments.
func TestHelperRefusesBadArguments(t *testing.T) {
	dir := t.TempDir()
	p := dir + "/lighthouse-arm"
	if err := os.WriteFile(p, []byte(HelperScript()), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"zzzzzzzz", "5", "debian", "never"}, {"0123abcd; id", "5", "debian", "never"}, {"0123abcd", "5s", "debian", "never"},
		{"0123abcd", "5", "rm", "never"}, {"0123abcd", "5", "debian", "$(id)"}, {"0123abcd", "5", "proxmox", "always"}, {}} {
		out, err := exec.Command("sh", append([]string{p}, args...)...).CombinedOutput()
		if err == nil {
			t.Errorf("accepted %v: %s", args, out)
		}
	}
}

// A line break starts a new shell command, so the gate must refuse it like any other separator.
func TestGateRefusesASecondCommand(t *testing.T) {
	p := t.TempDir() + "/gate"
	if err := os.WriteFile(p, []byte(GateScript()), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(c string) (string, error) {
		cmd := exec.Command("sh", p)
		cmd.Env = append(os.Environ(), "SSH_ORIGINAL_COMMAND="+c)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, _ := run("'df' '-Pk' '/' '/etc/debian_version' '/run/reboot-required'"); strings.Contains(out, "refused") {
		t.Fatalf("the restart check was refused: %s", out)
	}
	if out, err := run("'df' '-Pk' '/'"); err != nil {
		t.Fatalf("a command Lighthouse sends was refused: %v %s", err, out)
	}
	if out, _ := run("sudo -n -- 'docker' 'start' 'abc'"); strings.Contains(out, "refused") {
		t.Errorf("start was refused: %s", out)
	}
	for _, sep := range []string{"\n", ";", "&", "|", "\r\n"} {
		if out, err := run("'df' '-Pk' '/'" + sep + "echo broken-out"); err == nil || strings.Contains(out, "broken-out") {
			t.Errorf("a second command after %q got through: %s", sep, out)
		}
	}
}

// The check of a Docker host lists waiting packages with the same restricted key, and that is all apt may do.
func TestGateLetsAptOnlyList(t *testing.T) {
	p := t.TempDir() + "/gate"
	if err := os.WriteFile(p, []byte(GateScript()), 0o755); err != nil {
		t.Fatal(err)
	}
	for c, ok := range map[string]bool{"'env' 'LC_ALL=C' 'apt' 'list' '--upgradable'": true, "'env' 'LC_ALL=C' 'apt' 'list' '--upgradable' '-o' 'x'": false,
		"'env' 'LC_ALL=C' 'apt' 'install' 'x'": false, "'env' 'sh'": false} {
		cmd := exec.Command("sh", p)
		cmd.Env = append(os.Environ(), "SSH_ORIGINAL_COMMAND="+c)
		if out, _ := cmd.CombinedOutput(); strings.Contains(string(out), "refused") == ok {
			t.Errorf("%s: %s", c, out)
		}
	}
}

func TestGateLetsGitOnlyPullAndLook(t *testing.T) {
	p := t.TempDir() + "/gate"
	if err := os.WriteFile(p, []byte(GateScript()), 0o755); err != nil {
		t.Fatal(err)
	}
	for c, ok := range map[string]bool{
		"'git' '-C' '/opt/web' 'pull' '--ff-only'":                                     true,
		"'git' '-C' '/opt/web' 'config' '--get' 'remote.origin.url'":                   true,
		"'git' '-C' '/opt/web' 'rev-parse' '--abbrev-ref' '@{u}'":                      true,
		"'git' '-C' '/opt/web' 'rev-parse' '@{u}'":                                     true,
		"'git' '-C' '/opt/web' '-c' 'core.sshCommand=touch /tmp/x' 'pull' '--ff-only'": false,
		"'git' '-C' '/opt/web' 'config' 'core.sshCommand' 'x' 'pull' '--ff-only'":      false,
		"'git' '-C' '/opt/web' 'pull' '--ff-only' 'ext::sh -c x'":                      false,
		"'git' '-C' '/opt/web' 'clone' 'x'":                                            false,
		"'git' '--exec-path=/tmp' '-C' '/opt/web' 'pull' '--ff-only'":                  false,
		"'git' '-C' '/opt/*' '-c' 'a' 'pull' '--ff-only'":                              false,
	} {
		cmd := exec.Command("sh", p)
		cmd.Env = append(os.Environ(), "SSH_ORIGINAL_COMMAND="+c)
		if out, _ := cmd.CombinedOutput(); strings.Contains(string(out), "refused") == ok {
			t.Errorf("%s: %s", c, out)
		}
	}
}

func TestGateLetsSystemdRunOnlyReplaceLighthouse(t *testing.T) {
	p := t.TempDir() + "/gate"
	if err := os.WriteFile(p, []byte(GateScript()), 0o755); err != nil {
		t.Fatal(err)
	}
	quoted := "'" + strings.Join(SelfUp, "' '") + "'"
	for c, ok := range map[string]bool{"sudo -n -- " + quoted + " 'docker' 'compose' '-p' 'x' 'up' '-d' 'web'": true,
		"sudo -n -- " + quoted + " 'sh'": false, "sudo -n -- 'systemd-run' 'docker' 'compose' 'up'": false} {
		cmd := exec.Command("sh", p)
		cmd.Env = append(os.Environ(), "SSH_ORIGINAL_COMMAND="+c)
		if out, _ := cmd.CombinedOutput(); strings.Contains(string(out), "refused") == ok {
			t.Errorf("%s: %s", c, out)
		}
	}
	if !strings.Contains(Sudoers("x"), "/usr/bin/"+strings.Join(SelfUp, " ")+" docker compose ") {
		t.Error("the sudo rule does not allow it")
	}
}
