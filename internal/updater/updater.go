// Package updater builds the exact commands Lighthouse runs to update a container or a machine, and
// reads what it needs from Docker's labels and from df. Everything here is pure: no network, no
// shell. Commands are returned as argument lists, never as shell text, so nothing a container is
// called can reach a shell, and so a sudoers allowlist can name them.
package updater

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Docker Compose records where a container came from in these labels.
const (
	LabelProject    = "com.docker.compose.project"
	LabelService    = "com.docker.compose.service"
	LabelWorkingDir = "com.docker.compose.project.working_dir"
	LabelConfigs    = "com.docker.compose.project.config_files"
)

// Compose says how a container is managed by Docker Compose.
type Compose struct {
	Project     string
	Service     string
	WorkingDir  string
	ConfigFiles []string
}

var (
	nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	pathRe = regexp.MustCompile(`^/[A-Za-z0-9._/@+=-]{0,300}$`)
	// imageRe is a docker image reference: registry/path:tag@sha256:digest, characters only.
	imageRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,300}$`)
	idRe    = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// ErrNoCompose is why a container is shown as "update manually".
var ErrNoCompose = errors.New("this container was not started by Docker Compose (it has no compose labels), so update it manually")

// ParseCompose reads the compose labels of a container. A container without them, or with values
// that could not be passed safely as arguments, is not updatable by Lighthouse.
func ParseCompose(labels map[string]string) (Compose, error) {
	c := Compose{Project: labels[LabelProject], Service: labels[LabelService], WorkingDir: labels[LabelWorkingDir]}
	if c.Project == "" && c.Service == "" && c.WorkingDir == "" {
		return c, ErrNoCompose
	}
	switch {
	case c.Service == "" || c.WorkingDir == "":
		return c, errors.New("the compose labels are incomplete (the service or the project folder is missing), so update it manually")
	case !nameRe.MatchString(c.Service):
		return c, fmt.Errorf("the compose service name %q has characters Lighthouse will not pass to a command, so update it manually", c.Service)
	case c.Project != "" && !nameRe.MatchString(c.Project):
		return c, fmt.Errorf("the compose project name %q has characters Lighthouse will not pass to a command, so update it manually", c.Project)
	case !pathRe.MatchString(c.WorkingDir) || strings.Contains(c.WorkingDir, ".."):
		return c, fmt.Errorf("the compose project folder %q has characters Lighthouse will not pass to a command, so update it manually", c.WorkingDir)
	}
	if cf := labels[LabelConfigs]; cf != "" {
		for _, f := range strings.Split(cf, ",") {
			f = strings.TrimSpace(f)
			if f == "" {
				continue
			}
			if !pathRe.MatchString(f) || strings.Contains(f, "..") {
				return c, fmt.Errorf("the compose file path %q has characters Lighthouse will not pass to a command, so update it manually", f)
			}
			c.ConfigFiles = append(c.ConfigFiles, f)
		}
	}
	return c, nil
}

// base is the start of every compose command for this container.
func (c Compose) base() []string {
	a := []string{"docker", "compose"}
	if c.Project != "" {
		a = append(a, "-p", c.Project)
	}
	a = append(a, "--project-directory", c.WorkingDir)
	for _, f := range c.ConfigFiles {
		a = append(a, "-f", f)
	}
	return a
}

// PullCommand is "docker compose pull <service>".
func (c Compose) PullCommand() []string { return append(c.base(), "pull", c.Service) }

// UpCommand is "docker compose up -d <service>".
func (c Compose) UpCommand() []string { return append(c.base(), "up", "-d", c.Service) }

// RecreateCommand brings the service up again from whatever image its tag now points to.
// SelfUp starts a command as a unit of the machine, which goes on when the program that asked for it is gone.
var SelfUp = []string{"systemd-run", "--quiet", "--wait", "--collect", "--unit=lighthouse-self"}

// SelfUpCommand is UpCommand for Lighthouse itself.
func (c Compose) SelfUpCommand() []string { return append(slices.Clone(SelfUp), c.UpCommand()...) }

func (c Compose) RecreateCommand() []string {
	return append(c.base(), "up", "-d", "--force-recreate", c.Service)
}

// UpdateCommands are the two commands of an update, in order.
func (c Compose) UpdateCommands() [][]string { return [][]string{c.PullCommand(), c.UpCommand()} }

// GitCommands update a service that is built on the machine: get the new code, build it, start it. --ff-only stops
// rather than touch changes made on the machine.
func (c Compose) GitCommands() [][]string {
	return [][]string{{"git", "-C", c.WorkingDir, "pull", "--ff-only"}, append(c.base(), "build", "--pull", c.Service), c.UpCommand()}
}

// What is read of a Git folder after a pull. The gate script allows these and the pull, and no other use of git.
var (
	GitRemote = []string{"config", "--get", "remote.origin.url"}
	GitBranch = []string{"rev-parse", "--abbrev-ref", "@{u}"}
	GitCommit = []string{"rev-parse", "@{u}"}
)

// RollbackCommands put a previous image back under the tag the service uses, then recreate it. prevID is
// the image id the container ran before (sha256:...), ref its image reference.
func (c Compose) RollbackCommands(prevID, ref string) ([][]string, error) {
	if !idRe.MatchString(prevID) {
		return nil, errors.New("the previous image id was not recorded, so there is nothing to roll back to")
	}
	if !imageRe.MatchString(ref) || strings.HasPrefix(ref, "-") {
		return nil, errors.New("the image name is not one Lighthouse will pass to a command")
	}
	return [][]string{{"docker", "tag", prevID, ref}, c.RecreateCommand()}, nil
}

// Shell turns an argument list into one line for people to read. It is only ever shown, never run.
func Shell(argv []string) string {
	var b strings.Builder
	for i, a := range argv {
		if i > 0 {
			b.WriteByte(' ')
		}
		if a != "" && !strings.ContainsAny(a, " \t\n'\"\\$`;&|<>()*?[]{}!#~") {
			b.WriteString(a)
		} else {
			b.WriteString("'" + strings.ReplaceAll(a, "'", `'\''`) + "'")
		}
	}
	return b.String()
}

// Lines shows several commands, one per line.
func Lines(cmds [][]string) string {
	var out []string
	for _, c := range cmds {
		out = append(out, Shell(c))
	}
	return strings.Join(out, "\n")
}

// ValidImageRef reports whether ref can be passed as an argument.
func ValidImageRef(ref string) bool { return imageRe.MatchString(ref) && !strings.HasPrefix(ref, "-") }

// ValidImageID reports whether id is a full image id.
func ValidImageID(id string) bool { return idRe.MatchString(id) }

// DF is the free space on one mount.
type DF struct {
	Mount   string
	FreeMB  int64
	UsedPct int
}

// ParseDF reads the output of "df -Pk <paths>" (POSIX format, 1 KiB blocks).
func ParseDF(out string) ([]DF, error) {
	var res []DF
	for i, ln := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(ln)
		if i == 0 && len(f) > 0 && f[0] == "Filesystem" {
			continue
		}
		if len(f) < 6 {
			continue
		}
		avail, err := strconv.ParseInt(f[3], 10, 64)
		if err != nil {
			continue
		}
		pct, _ := strconv.Atoi(strings.TrimSuffix(f[4], "%"))
		res = append(res, DF{Mount: strings.Join(f[5:], " "), FreeMB: avail / 1024, UsedPct: pct})
	}
	if len(res) == 0 {
		return nil, errors.New("could not read the disk space from df")
	}
	return res, nil
}

// DiskOK checks every mount has at least minFreeMB free. It returns a sentence for the log and an error when not.
func DiskOK(out string, minFreeMB int) (string, error) {
	fs, err := ParseDF(out)
	if err != nil {
		return "", err
	}
	var parts []string
	for _, d := range fs {
		parts = append(parts, fmt.Sprintf("%s has %d MB free (%d%% used)", d.Mount, d.FreeMB, d.UsedPct))
		if d.FreeMB < int64(minFreeMB) {
			return "", fmt.Errorf("not enough disk space: %s, and an update needs at least %d MB. Free some space first", d.Mount+" has only "+strconv.FormatInt(d.FreeMB, 10)+" MB free", minFreeMB)
		}
	}
	return strings.Join(parts, "; "), nil
}

// DFCommand is the read-only command that measures free space where Docker keeps its images and on /.
func DFCommand(docker bool) []string {
	if docker {
		return []string{"df", "-Pk", "/", "/var/lib/docker"}
	}
	return []string{"df", "-Pk", "/", "/var"}
}
