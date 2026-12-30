package checks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/crane"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// DigestFn and ListTagsFn are replaceable so tests never touch the network.
var (
	DigestFn = func(ctx context.Context, ref string) (string, error) {
		return crane.Digest(ref, registryOpts(ctx, ref)...) // a HEAD request: free on Docker Hub
	}
	ListTagsFn = func(ctx context.Context, repo string) ([]string, error) {
		return crane.ListTags(repo, registryOpts(ctx, repo)...)
	}
	// TagCacheTTL keeps big tag lists (Immich has ~35,000 tags, 1.5 MB) from being refetched every scan.
	TagCacheTTL = 12 * time.Hour
)

// RegistryAuth looks up the stored login for a registry host such as ghcr.io or docker.io. It is set
// by the web server, which owns the vault; nil or "not found" means anonymous access.
var RegistryAuth func(host string) (user, secret string, ok bool)

// RegistryHost is the name credentials are stored under: Docker Hub is always docker.io.
func RegistryHost(ref string) string {
	r, err := name.ParseReference(ref)
	if err != nil {
		return ""
	}
	h := r.Context().RegistryStr()
	if h == "index.docker.io" {
		return "docker.io"
	}
	return strings.ToLower(h)
}

func registryOpts(ctx context.Context, ref string) []crane.Option {
	opts := []crane.Option{crane.WithContext(ctx), crane.WithTransport(&cappedTransport{left: maxRegistry})}
	if RegistryAuth != nil {
		if u, p, ok := RegistryAuth(RegistryHost(ref)); ok {
			opts = append(opts, crane.WithAuth(authn.FromConfig(authn.AuthConfig{Username: u, Password: p})))
		}
	}
	return opts
}

// maxRegistry is how much one question to a registry may bring in, all pages together.
const maxRegistry = 16 << 20

// cappedTransport lets the answers to one question add up to a limited size. The registry library has none.
type cappedTransport struct {
	mu   sync.Mutex
	left int
}

func (c *cappedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := remote.DefaultTransport.RoundTrip(r)
	if err == nil {
		resp.Body = &cappedBody{resp.Body, c}
	}
	return resp, err
}

type cappedBody struct {
	io.ReadCloser
	c *cappedTransport
}

func (b *cappedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.c.mu.Lock()
	defer b.c.mu.Unlock()
	if b.c.left -= n; b.c.left < 0 {
		b.ReadCloser.Close() // the library leaves it open after an error
		return 0, errors.New("the registry sent more than 16 MB, so its answer was not used")
	}
	return n, err
}

type cachedTags struct {
	tags []string
	at   time.Time
}

var (
	tagMu    sync.Mutex
	tagCache = map[string]cachedTags{}
)

func listTagsCached(ctx context.Context, repo string, force bool) ([]string, error) {
	tagMu.Lock()
	c, ok := tagCache[repo]
	tagMu.Unlock()
	if ok && !force && time.Since(c.at) < TagCacheTTL {
		return c.tags, nil
	}
	tags, err := ListTagsFn(ctx, repo)
	if err != nil {
		return nil, err
	}
	tagMu.Lock()
	tagCache[repo] = cachedTags{tags, time.Now()}
	tagMu.Unlock()
	return tags, nil
}

var verRe = regexp.MustCompile(`^(v?)(\d+(?:\.\d+)+)(.*)$`)

type tagVer struct {
	prefix, suffix string
	nums           []int
}

func parseTag(t string) (tagVer, bool) {
	m := verRe.FindStringSubmatch(t)
	if m == nil {
		return tagVer{}, false
	}
	var nums []int
	for _, s := range strings.Split(m[2], ".") {
		n, err := strconv.Atoi(s)
		if err != nil {
			return tagVer{}, false
		}
		nums = append(nums, n)
	}
	return tagVer{m[1], m[3], nums}, true
}

func (a tagVer) less(b tagVer) bool {
	for i := range a.nums {
		if a.nums[i] != b.nums[i] {
			return a.nums[i] < b.nums[i]
		}
	}
	return false
}

// NewerPinnedTags finds, among tags with the same shape (v-prefix, number of
// components, suffix like -alpine), the highest newer tag within the same major
// version and the highest newer tag overall. Major jumps (postgres 16 -> 19) are
// reported separately so they are never presented as routine updates.
func NewerPinnedTags(current string, tags []string) (sameMajor, overall string) {
	cur, ok := parseTag(current)
	if !ok {
		return "", ""
	}
	bestSame, bestAll := cur, cur
	for _, t := range tags {
		v, ok := parseTag(t)
		if !ok || v.prefix != cur.prefix || v.suffix != cur.suffix || len(v.nums) != len(cur.nums) {
			continue
		}
		if bestAll.less(v) {
			bestAll, overall = v, t
		}
		if v.nums[0] == cur.nums[0] && bestSame.less(v) {
			bestSame, sameMajor = v, t
		}
	}
	return sameMajor, overall
}

// Image checks one running image. localDigests are the image's RepoDigests
// (what Docker reports as repo@sha256:...). For a full version tag it lists tags;
// for a moving tag it compares the registry digest with the local one.
func Image(ctx context.Context, ref string, localDigests []string) Result {
	r := Result{System: "image:" + ref, Checked: time.Now()}
	parsed, err := name.ParseReference(ref)
	if err != nil {
		r.Err = err
		return r
	}
	tag := parsed.Identifier()
	if _, pinned := parseTag(tag); pinned {
		r.Installed = tag
		tags, err := listTagsCached(ctx, parsed.Context().String(), Fresh(ctx))
		if err != nil {
			r.Err = fmt.Errorf("list tags: %w", err)
			return r
		}
		same, all := NewerPinnedTags(tag, tags)
		r.Available = same
		if all != "" && all != same {
			r.Notes = append(r.Notes, "major version available: "+all)
		}
		return r
	}
	remote, err := DigestFn(ctx, ref)
	if err != nil {
		r.Err = fmt.Errorf("digest: %w", err)
		return r
	}
	r.Installed, r.Available = "tag "+tag, "tag "+tag
	for _, d := range localDigests {
		if strings.HasSuffix(d, "@"+remote) || d == remote {
			r.Available = "" // same digest, up to date
			return r
		}
	}
	r.Notes = append(r.Notes, "registry digest "+shortDigest(remote)+" differs from local")
	return r
}

func shortDigest(d string) string {
	if len(d) > 19 {
		return d[:19]
	}
	return d
}
