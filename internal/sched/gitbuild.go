package sched

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/patch"
	"github.com/faithbhasi/lighthouse/internal/store"
	"github.com/faithbhasi/lighthouse/internal/updater"
)

// GitBuild is what the last update of a container built on its own machine used. A check compares it with GitHub, so
// it needs no login.
type GitBuild struct{ Image, Repo, Branch, Commit string }

func gitKey(tid int64, name string) string {
	return store.GitPrefix + strconv.FormatInt(tid, 10) + ":" + name
}

// GitBuild is empty for a container that Lighthouse never built.
func (s *Scheduler) GitBuild(tid int64, name string) GitBuild {
	f := strings.Fields(s.Store.Setting(gitKey(tid, name), ""))
	if len(f) != 4 {
		return GitBuild{}
	}
	return GitBuild{f[0], f[1], f[2], f[3]}
}

// builtHere is true when the image was built on the machine: Lighthouse built it, or the last check found no registry
// that has it.
func (s *Scheduler) builtHere(tid int64, c checks.Container) bool {
	if g := s.GitBuild(tid, c.Name); g.Image != "" && g.Image == c.ImageID {
		return true
	}
	rs, _ := s.Store.Results()
	r := rs[tid]
	return r != nil && slices.ContainsFunc(r.Notes, func(n string) bool { return checks.IsBuiltLocally(n, c.Name) })
}

var (
	githubRe = regexp.MustCompile(`^(?:https://(?:[^/@\s]*@)?github\.com/|git@github\.com:|ssh://git@github\.com/)([A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_.-]+?)(?:\.git)?/?$`)
	branchRe = regexp.MustCompile(`^[^/\s]+/([A-Za-z0-9][A-Za-z0-9._/-]*)$`)
	commitRe = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// githubRepo is owner/name of a remote on GitHub, or "". A login in the address is left behind here.
func githubRepo(remote string) string {
	if m := githubRe.FindStringSubmatch(strings.TrimSpace(remote)); m != nil {
		return m[1]
	}
	return ""
}

// gitBuilt reads what was just pulled, as "repo branch commit", or "" when the code is not from GitHub. The remote may
// hold a login, so it is not logged.
func gitBuilt(ctx context.Context, ex patch.Executor, dir string) string {
	read := func(argv ...string) string {
		out, err := patch.Run(ctx, ex, false, append([]string{"git", "-C", dir}, argv...)...)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(out)
	}
	repo := githubRepo(read(updater.GitRemote...))
	branch := branchRe.FindStringSubmatch(read(updater.GitBranch...))
	commit := read(updater.GitCommit...)
	if repo == "" || branch == nil || !commitRe.MatchString(commit) {
		return ""
	}
	return repo + " " + branch[1] + " " + commit
}

// gitWhy says in plain words why git could not get the new code, or "" when it is something else.
func gitWhy(dir, out string) string {
	has := func(xs ...string) bool {
		return slices.ContainsFunc(xs, func(x string) bool { return strings.Contains(out, x) })
	}
	switch {
	case has("not a git repository", "cannot change to"):
		return dir + " is not a Git folder, so Lighthouse cannot get new code for this container. Update it by hand"
	case has("dubious ownership"):
		return dir + " belongs to another user than the update login. Use the login that owns the folder"
	case has("would be overwritten", "Not possible to fast-forward", "unmerged", "unfinished merge"):
		return "the code in " + dir + " was changed on the machine, so new code cannot be put on top of it. Sort that out there first"
	case has("could not read Username", "Authentication failed", "Permission denied (publickey", "Repository not found"):
		return "the repository of " + dir + " asks for a login that this user does not have on the machine"
	case has("no tracking information", "not currently on a branch"):
		return "the code in " + dir + " does not follow a branch, so there is nothing to pull"
	case has("Could not resolve host", "unable to access"):
		return "the machine could not reach the repository of " + dir
	case has("git: not found", "git: command not found"):
		return "Git is not installed on the machine"
	case has("refused"):
		return "the restricted SSH key does not allow git yet. Copy lighthouse-ssh-gate to the machine again, from its update settings"
	}
	return ""
}
