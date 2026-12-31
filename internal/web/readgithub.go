package web

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/store"
)

// readGitHub asks GitHub whether there is newer code for the containers that an update built on the machine. The update
// remembered what it built, so this needs no login and does not touch the machine.
func (s *Server) readGitHub(ctx context.Context, t *store.Target, res *checks.Result) {
	if t.Kind != "docker" || !slices.ContainsFunc(res.Resources, func(r checks.Resource) bool { return s.Sched.GitBuild(t.ID, r.Name).Repo != "" }) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cts, err := checks.DockerContainers(ctx, dockerClient(), t.Config["url"])
	if err != nil {
		return
	}
	type answer struct {
		sha string
		err error
	}
	asked := map[string]answer{}
	for _, c := range cts {
		g := s.Sched.GitBuild(t.ID, c.Name)
		i := slices.IndexFunc(res.Notes, func(n string) bool { return checks.IsBuiltLocally(n, c.Name) })
		if g.Image != c.ImageID || i < 0 {
			continue // built or pulled by someone else since
		}
		k := g.Repo + " " + g.Branch
		a, ok := asked[k]
		if !ok {
			a.sha, a.err = checks.GitHubHead(ctx, checks.HTTPClient(nil, 15*time.Second), g.Repo, g.Branch)
			asked[k] = a
		}
		switch {
		case errors.Is(a.err, checks.ErrGitHubPrivate): // stays "built locally"
		case a.err != nil:
			res.Notes[i], res.Partial = c.Name+": could not check for newer code: "+a.err.Error(), true
		default:
			res.Notes = slices.Delete(res.Notes, i, i+1)
			if a.sha != g.Commit {
				res.Pending = append(res.Pending, c.Name+": newer code on GitHub ("+g.Commit[:7]+" -> "+a.sha[:7]+")")
			}
		}
	}
}
