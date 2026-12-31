package checks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// GitHubAPI is a variable for the tests only.
var GitHubAPI = "https://api.github.com"

// ErrGitHubPrivate means that GitHub shows no such branch to a visitor without a login.
var ErrGitHubPrivate = errors.New("GitHub does not show this repository without a login")

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// GitHubHead is the newest commit of a branch, asked without a login. repo is owner/name.
func GitHubHead(ctx context.Context, c *http.Client, repo, branch string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", GitHubAPI+"/repos/"+repo+"/commits/heads/"+branch, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github.sha")
	req.Header.Set("User-Agent", "lighthouse")
	resp, err := c.Do(req)
	if err != nil {
		return "", errors.New("GitHub did not answer")
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	sha := strings.TrimSpace(string(b))
	switch {
	case resp.StatusCode == 404:
		return "", ErrGitHubPrivate
	case resp.StatusCode == 403 || resp.StatusCode == 429:
		return "", errors.New("GitHub allows only 60 questions an hour without a login, try again later")
	case resp.StatusCode != 200 || !shaRe.MatchString(sha):
		return "", fmt.Errorf("GitHub answered with an error (%d)", resp.StatusCode)
	}
	return sha, nil
}

// IsBuiltLocally is true for the note that says so about this container.
func IsBuiltLocally(note, name string) bool {
	return strings.HasPrefix(note, name+": ") && strings.Contains(note, " is "+BuiltLocallyMark+" (")
}
