package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type DockerOpts struct {
	// ManualOnly names containers whose updates must be flagged "read the release notes first".
	ManualOnly map[string]bool
	// Host is the machine's own address, for links to published ports.
	Host string
	// Stats turns on per-container CPU and memory readings (one extra call per running container).
	Stats bool
}

type dockerContainer struct {
	ID         string `json:"Id"`
	Names      []string
	Image      string
	ImageID    string
	Created    int64
	State      string
	Status     string
	Labels     map[string]string
	SizeRootFs int64 // image and own files; only in an answer that was asked for sizes
	Ports      []dockerPort

	NetworkSettings struct{ Networks map[string]dockerNet }
}

func getJSON(ctx context.Context, c *http.Client, url string, out any) error {
	req, err := newRequest(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 403 {
		return fmt.Errorf("403 from the Docker API: the socket proxy blocks %s (enable the matching section, e.g. CONTAINERS=1, IMAGES=1, INFO=1)", url[strings.LastIndex(url, "/"):])
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
}

type dockerStats struct {
	CPUStats    dockerCPU `json:"cpu_stats"`
	PreCPUStats dockerCPU `json:"precpu_stats"`
	MemoryStats struct {
		Usage uint64            `json:"usage"`
		Limit uint64            `json:"limit"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
}

type dockerCPU struct {
	CPUUsage struct {
		Total uint64 `json:"total_usage"`
	} `json:"cpu_usage"`
	System uint64 `json:"system_cpu_usage"`
}

// Docker lists containers through a read-only Docker socket proxy, checks each
// distinct image against its registry, and (optionally) reads CPU and memory.
func Docker(ctx context.Context, c *http.Client, base string, o DockerOpts) Result {
	r := Result{System: "docker", Checked: time.Now()}
	base = strings.TrimRight(base, "/")
	var list []dockerContainer
	if err := getJSON(ctx, c, base+"/containers/json?all=1", &list); err != nil {
		r.Err = err
		return r
	}
	var info struct {
		MemTotal        uint64
		NCPU            int
		LiveRestore     bool `json:"LiveRestoreEnabled"`
		ServerVersion   string
		ContainersCount int `json:"Containers"`
	}
	if err := getJSON(ctx, c, base+"/info", &info); err == nil {
		lr := "disabled"
		if info.LiveRestore {
			lr = "enabled"
		}
		r.Installed = "Docker " + info.ServerVersion
		r.Notes = append(r.Notes, "docker live-restore: "+lr)
	}

	if Live(ctx) {
		return dockerLive(ctx, c, base, list, info.MemTotal, o, r)
	}

	r.Found, r.FoundAll = foundContainers(list, dockerDrivers(ctx, c, base), o.Host), true

	// 1. image inspect, once per image id
	digests := map[string][]string{}
	inspected := map[string]bool{} // images whose inspect call worked
	seenImg := map[string]bool{}
	var mu sync.Mutex
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for _, ct := range list {
		if seenImg[ct.ImageID] {
			continue
		}
		seenImg[ct.ImageID] = true
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var img struct{ RepoDigests []string }
			if err := getJSON(ctx, c, base+"/images/"+id+"/json", &img); err == nil {
				mu.Lock()
				digests[id] = img.RepoDigests
				inspected[id] = true
				mu.Unlock()
			}
		}(ct.ImageID)
	}
	wg.Wait()

	// 2. registry check, once per distinct image reference
	type verdict struct{ res Result }
	verdicts := map[string]verdict{}
	seenRef := map[string]bool{}
	// Two containers can run the same tag from different images (one recreated after a pull, one
	// not), so a verdict belongs to the tag and the image it is running.
	vkey := func(ct dockerContainer) string { return ct.Image + "\x00" + ct.ImageID }
	for _, ct := range list {
		ref := ct.Image
		if strings.HasPrefix(ref, "sha256:") || strings.Contains(ref, "@sha256:") {
			continue // untagged or pinned by digest: nothing to compare
		}
		if seenRef[vkey(ct)] {
			continue
		}
		seenRef[vkey(ct)] = true
		if inspected[ct.ImageID] && len(digests[ct.ImageID]) == 0 {
			// Built or loaded on this host: it has no registry digest, so there is nothing to compare.
			// A namespaced name (owner/app) looks like a registry image, so say it is not being checked.
			noteBuiltLocally(&r, ct)
			continue
		}
		wg.Add(1)
		go func(ref, imgID, key string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			v := Image(cctx, ref, digests[imgID])
			mu.Lock()
			verdicts[key] = verdict{v}
			mu.Unlock()
		}(ref, ct.ImageID, vkey(ct))
	}
	wg.Wait()

	// 3. optional stats for running containers
	stats, sizes := map[string]*dockerStats{}, map[string]int64{}
	if o.Stats {
		stats = collectStats(ctx, c, base, list)
		// Docker adds the sizes up on request, which can take a while: not in a live poll, and never a reason to fail
		sctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		var sized []dockerContainer
		getJSON(sctx, c, base+"/containers/json?all=1&size=1", &sized)
		cancel()
		for _, x := range sized {
			sizes[x.ID] = x.SizeRootFs
		}
	}

	sort.Slice(list, func(i, j int) bool { return ctName(list[i]) < ctName(list[j]) })
	var statsFail int
	diskUsed, disk := selfDisk(list)
	for _, ct := range list {
		n := ctName(ct)
		res := containerResource(ct, stats[ct.ID], info.MemTotal)
		res.DiskUsed, res.DiskMax, res.HostDisk = sizes[ct.ID], disk, diskUsed
		if stats[ct.ID] == nil && o.Stats && ct.State == "running" {
			statsFail++
		}
		r.Resources = append(r.Resources, res)

		if strings.HasPrefix(ct.Image, "sha256:") {
			// Docker shows the bare image id when the tag has moved on to a newer image: the
			// container still runs the old one, so it needs recreating.
			r.Notes = append(r.Notes, fmt.Sprintf("%s: runs an image that is no longer tagged. A newer image was probably pulled but the container was not recreated", n))
			continue
		}
		if !inspected[ct.ImageID] {
			// Without the image's own digests a moved tag cannot be told from an unchanged one.
			r.Partial = true
			r.Notes = append(r.Notes, fmt.Sprintf("%s: could not inspect the image, so a changed tag cannot be detected", n))
		}
		v, ok := verdicts[vkey(ct)]
		if !ok {
			continue
		}
		if v.res.Err != nil && (looksLocal(ct.Image, v.res.Err) || (IsSelf(Container{Name: n, ID: ct.ID}) && refused(v.res.Err))) {
			// The registry does not know this image: it was built on this host (it may carry a
			// leftover digest from an old pull or push), so there is nothing to compare.
			noteBuiltLocally(&r, ct)
			continue
		}
		if v.res.Err != nil {
			r.Partial = true // this container's updates are unknown, not gone
			r.Notes = append(r.Notes, fmt.Sprintf("%s: could not check %s: %s", n, ct.Image, PlainRegistryError(v.res.Err)))
			continue
		}
		if v.res.Available == "" {
			for _, nt := range v.res.Notes {
				if strings.HasPrefix(nt, "major version available") {
					r.Notes = append(r.Notes, fmt.Sprintf("%s: %s", n, nt))
				}
			}
			continue
		}
		var line string
		if strings.HasPrefix(v.res.Installed, "tag ") { // moving tag: same name, new content
			line = fmt.Sprintf("%s: newer image behind %s", n, ct.Image)
		} else {
			line = fmt.Sprintf("%s: %s -> %s", n, v.res.Installed, v.res.Available)
		}
		if o.ManualOnly[n] {
			line += " (manual only: read the release notes first)"
		}
		r.Pending = append(r.Pending, line)
		for _, nt := range v.res.Notes {
			if strings.HasPrefix(nt, "major version available") {
				r.Notes = append(r.Notes, fmt.Sprintf("%s: %s", n, nt))
			}
		}
	}
	if statsFail > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("usage unavailable for %d containers (does the socket proxy allow container stats?)", statsFail))
	}
	return r
}

// BuiltLocallyMark is in the note of a container with no registry image to compare. The UI shows
// it as a neutral "built locally" state, never as a failed check.
const BuiltLocallyMark = "built locally"

func noteBuiltLocally(r *Result, ct dockerContainer) {
	r.Notes = append(r.Notes, fmt.Sprintf("%s: %s is %s (no registry image to compare), so it is not checked", ctName(ct), ct.Image, BuiltLocallyMark))
}

// refused is true when a registry answered "no" (denied, unauthorized): for Lighthouse's own image that
// means it was built here and never published, which is not a failed check.
func refused(err error) bool {
	m := strings.ToUpper(err.Error())
	return strings.Contains(m, "DENIED") || strings.Contains(m, "UNAUTHORIZED")
}

// PlainRegistryError turns what a registry answered into one short sentence a person can act on: no
// addresses, no tokens, no raw protocol text.
func PlainRegistryError(err error) string {
	m := strings.ToUpper(err.Error())
	switch {
	case strings.Contains(m, "DENIED") || strings.Contains(m, "UNAUTHORIZED") || strings.Contains(m, "FORBIDDEN"):
		return "the registry refused access. The image may be private: add a login under Settings, Logins and credentials, Registry logins."
	case strings.Contains(m, "TOOMANYREQUESTS") || strings.Contains(m, "RATE LIMIT") || strings.Contains(m, "429"):
		return "the registry's rate limit was reached. It will be tried again at the next check."
	case strings.Contains(m, "NO SUCH HOST") || strings.Contains(m, "TIMEOUT") || strings.Contains(m, "DEADLINE") || strings.Contains(m, "CONNECTION REFUSED") || strings.Contains(m, "EOF") || strings.Contains(m, "TLS"):
		return "the registry could not be reached. Check the network and try again."
	case strings.Contains(m, "NOT FOUND") || strings.Contains(m, "404") || strings.Contains(m, "MANIFEST_UNKNOWN"):
		return "the registry does not have this image or tag."
	}
	return "the registry gave an answer Lighthouse could not use. Try Check again."
}

// looksLocal reports whether a registry error means the image simply is not there. Docker Hub
// answers UNAUTHORIZED for a repository that does not exist, so that counts for a bare name such
// as "meettunes:latest"; a namespaced image with UNAUTHORIZED may need a registry login, so it
// stays a failure.
func looksLocal(ref string, err error) bool {
	m := err.Error()
	if strings.Contains(m, "NAME_UNKNOWN") || strings.Contains(m, "MANIFEST_UNKNOWN") || strings.Contains(m, "NOT_FOUND") {
		return true
	}
	return !strings.Contains(ref, "/") && (strings.Contains(m, "UNAUTHORIZED") || strings.Contains(m, "DENIED"))
}

func ctName(ct dockerContainer) string {
	if len(ct.Names) > 0 {
		return strings.TrimPrefix(ct.Names[0], "/")
	}
	if len(ct.ID) > 12 {
		return ct.ID[:12]
	}
	return ct.ID
}

// collectStats reads CPU and memory of every running container, a few at a time.
func collectStats(ctx context.Context, c *http.Client, base string, list []dockerContainer) map[string]*dockerStats {
	stats := map[string]*dockerStats{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for _, ct := range list {
		if ct.State != "running" {
			continue
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			var st dockerStats
			if err := getJSON(cctx, c, base+"/containers/"+id+"/stats?stream=false", &st); err == nil {
				mu.Lock()
				stats[id] = &st
				mu.Unlock()
			}
		}(ct.ID)
	}
	wg.Wait()
	return stats
}

// selfDisk reads the disk Docker keeps its containers on. Docker does not tell its size, but when Lighthouse is one
// of the containers its own root is on that disk.
func selfDisk(list []dockerContainer) (used, total int64) {
	var fs syscall.Statfs_t
	if !slices.ContainsFunc(list, func(ct dockerContainer) bool { return IsSelf(Container{Name: ctName(ct), ID: ct.ID}) }) || syscall.Statfs("/", &fs) != nil {
		return 0, 0
	}
	return int64(fs.Blocks-fs.Bfree) * int64(fs.Bsize), int64(fs.Blocks) * int64(fs.Bsize)
}

// ctFailed says why a container failed, or nothing. Codes 137 and 143 are what a container that was told to stop
// ends with, so they are not a failure.
func ctFailed(ct dockerContainer) string {
	switch ct.State {
	case "dead":
		return "dead"
	case "restarting":
		return "keeps restarting"
	case "exited":
		var code int
		if fmt.Sscanf(ct.Status, "Exited (%d)", &code); code != 0 && code != 137 && code != 143 {
			return "exited with code " + strconv.Itoa(code)
		}
	case "running":
		if strings.Contains(ct.Status, "(unhealthy)") {
			return "unhealthy"
		}
	}
	return ""
}

// containerResource turns one container and its stats into a Resource.
var (
	upFor   = regexp.MustCompile(`^Up (Less than a|About an?|\d+) (second|minute|hour|day|week|month|year)s?\b`)
	upUnits = map[string]int64{"second": 1, "minute": 60, "hour": 3600, "day": 86400, "week": 7 * 86400, "month": 30 * 86400, "year": 365 * 86400}
)

// ctUptime reads the seconds from "Up 3 days (healthy)". Docker rounds it down, to weeks after two weeks; the exact
// start would take one more call per container.
func ctUptime(status string) int64 {
	m := upFor.FindStringSubmatch(status)
	if m == nil {
		return 0
	}
	n, err := strconv.ParseInt(m[1], 10, 32)
	if err != nil { // "About an" and "Less than a"
		n = 1
	}
	return n * upUnits[m[2]]
}

func containerResource(ct dockerContainer, st *dockerStats, memTotal uint64) Resource {
	res := Resource{Name: ctName(ct), Type: "container", Status: ct.State, Failed: ctFailed(ct), Detail: ct.Image, Uptime: ctUptime(ct.Status)}
	if st == nil {
		return res
	}
	if sd := float64(st.CPUStats.System) - float64(st.PreCPUStats.System); sd > 0 {
		res.CPUPct = (float64(st.CPUStats.CPUUsage.Total) - float64(st.PreCPUStats.CPUUsage.Total)) / sd * 100
	}
	used := st.MemoryStats.Usage
	for _, k := range []string{"inactive_file", "total_inactive_file"} { // cgroup v2, then v1
		if v, ok := st.MemoryStats.Stats[k]; ok && v < used {
			used -= v
			break
		}
	}
	res.MemUsed = int64(used)
	res.MemMax = int64(st.MemoryStats.Limit) // the whole machine's memory when the container has no limit
	if memTotal > 0 {
		res.MemMax, res.HostMem = min(res.MemMax, int64(memTotal)), int64(memTotal)
	}
	return res
}

// dockerLive is the live-status poll: container state and usage only. It makes no registry lookups
// and leaves the pending list alone (Result.Pending stays nil and the caller keeps the old one).
func dockerLive(ctx context.Context, c *http.Client, base string, list []dockerContainer, memTotal uint64, o DockerOpts, r Result) Result {
	stats := map[string]*dockerStats{}
	if o.Stats {
		stats = collectStats(ctx, c, base, list)
	}
	sort.Slice(list, func(i, j int) bool { return ctName(list[i]) < ctName(list[j]) })
	diskUsed, disk := selfDisk(list)
	for _, ct := range list {
		res := containerResource(ct, stats[ct.ID], memTotal)
		res.DiskMax, res.HostDisk = disk, diskUsed
		r.Resources = append(r.Resources, res)
	}
	return r
}

var oldCouldNot = regexp.MustCompile(`^(.+?): could not check (\S+): (.*)$`)

// NormalizeNotes rewrites notes stored by an older version so they read like new ones: a registry error
// in plain words, and Lighthouse's own unpublished image as built locally rather than a failed check.
// Notes already in the new wording pass through unchanged.
func NormalizeNotes(notes []string) []string {
	out := make([]string, len(notes))
	for i, n := range notes {
		out[i] = n
		m := oldCouldNot.FindStringSubmatch(n)
		if m == nil || strings.HasPrefix(m[3], "the registry ") {
			continue
		}
		raw := errors.New(m[3])
		if refused(raw) && ownImage.MatchString(m[2]) {
			out[i] = fmt.Sprintf("%s: %s is %s (no registry image to compare), so it is not checked", m[1], m[2], BuiltLocallyMark)
			continue
		}
		if strings.Contains(strings.ToUpper(m[3]), "HTTP") || refused(raw) || len(m[3]) > 140 {
			out[i] = fmt.Sprintf("%s: could not check %s: %s", m[1], m[2], PlainRegistryError(raw))
		}
	}
	return out
}

var ownImage = regexp.MustCompile(`(^|/)lighthouse(:|@|$)`)
