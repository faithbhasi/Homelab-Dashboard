package checks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
)

// Container is one row of the start/stop screen.
type Container struct {
	ID, Name, Image, State, Status string
	ImageID                        string            // the image the container runs (sha256:...)
	Labels                         map[string]string // includes the Docker Compose labels
}

// Off is true for a container that is switched off, not for one that failed.
func (c Container) Off() bool {
	return Resource{Status: c.State, Failed: ctFailed(dockerContainer{State: c.State, Status: c.Status})}.Off()
}

var containerIDRe = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// ValidContainerID reports whether id looks like a Docker container id. Nothing else is ever put in a URL.
func ValidContainerID(id string) bool { return containerIDRe.MatchString(id) }

// DockerContainers lists every container, running or not, through the socket proxy.
func DockerContainers(ctx context.Context, c *http.Client, base string) ([]Container, error) {
	base = strings.TrimRight(base, "/")
	var list []dockerContainer
	if err := getJSON(ctx, c, base+"/containers/json?all=1", &list); err != nil {
		return nil, err
	}
	out := make([]Container, 0, len(list))
	for _, ct := range list {
		out = append(out, Container{ID: ct.ID, Name: ctName(ct), Image: ct.Image, State: ct.State, Status: ct.Status, ImageID: ct.ImageID, Labels: ct.Labels})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ImageLabels reads the labels an image was built with. A container inherits them.
func ImageLabels(ctx context.Context, c *http.Client, base, id string) (map[string]string, error) {
	var img struct {
		Config struct{ Labels map[string]string }
	}
	err := getJSON(ctx, c, strings.TrimRight(base, "/")+"/images/"+url.PathEscape(id)+"/json", &img)
	return img.Config.Labels, err
}

// ErrProxyReadOnly is what DockerControl returns when the socket proxy does not allow writes.
var ErrProxyReadOnly = errors.New("the Docker socket proxy is read-only")

// DockerReadOnly reports whether the socket proxy refuses writes. It asks to start a container that cannot exist,
// so nothing happens when it does not refuse.
func DockerReadOnly(ctx context.Context, c *http.Client, base string) bool {
	return errors.Is(DockerControl(ctx, c, base, strings.Repeat("0", 64), "start"), ErrProxyReadOnly)
}

// DockerControl starts, stops or restarts one container. It is the only write Lighthouse ever makes to Docker,
// and it needs a socket proxy that allows POST (see docs/docker-control.md).
func DockerControl(ctx context.Context, c *http.Client, base, id, action string) error {
	if !ValidContainerID(id) {
		return fmt.Errorf("not a container id")
	}
	if action != "start" && action != "stop" && action != "restart" {
		return fmt.Errorf("unknown action %q", action)
	}
	url := strings.TrimRight(base, "/") + "/containers/" + id + "/" + action
	req, err := newRequest(ctx, "POST", url, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	switch resp.StatusCode {
	case 204, 304: // done, or already in that state
		return nil
	case 403:
		return ErrProxyReadOnly
	case 404:
		return fmt.Errorf("that container no longer exists")
	}
	return fmt.Errorf("Docker answered HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
}

// IsSelf stops Lighthouse from switching itself off (it could not be switched back on from here).
func IsSelf(c Container) bool {
	if c.Name == "lighthouse" {
		return true
	}
	h, _ := os.Hostname()
	return h != "" && len(h) >= 12 && strings.HasPrefix(c.ID, h)
}

// IsProxy is the Docker socket proxy Lighthouse talks through. Stopping it would cut Lighthouse off
// from Docker, and starting it again is not possible from here.
func IsProxy(c Container) bool {
	n, i := strings.ToLower(c.Name), strings.ToLower(c.Image)
	return strings.Contains(n, "socket-proxy") || strings.Contains(n, "docker-proxy") || strings.Contains(i, "docker-socket-proxy")
}
