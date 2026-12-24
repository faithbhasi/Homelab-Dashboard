package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

func composeCtr(id, name, image string) map[string]any {
	return map[string]any{"Id": id, "Names": []string{"/" + name}, "Image": image, "ImageID": "sha256:" + strings.Repeat("a", 64), "State": "running", "Status": "Up 2 hours",
		"Labels": map[string]string{"com.docker.compose.project": "stack", "com.docker.compose.service": name,
			"com.docker.compose.project.working_dir": "/opt/stack", "com.docker.compose.project.config_files": "/opt/stack/compose.yml"}}
}

// A Docker system with web (Manual policy), api (Auto) and db (a database: Never) that all have an update.
func selectionHarness(t *testing.T) (h *harness, id int64, tok string) {
	h = newHarness(t)
	h.login()
	list := []map[string]any{
		composeCtr("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "web", "nginx:1.27"),
		composeCtr("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "api", "example/api:1.0"),
		composeCtr("cccccccccccccccccccccccccccccccc", "db", "postgres:16"),
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(list) }))
	t.Cleanup(proxy.Close)
	id, _ = h.st.CreateTarget("Docker VM", "docker", map[string]string{"url": proxy.URL, "patch_addr": "10.0.0.7", "patch_host_key": updHostKey, "mode": "manual"})
	h.st.SetContainerPolicy(id, "api", jobs.PolicyAuto)
	h.st.SaveResult(id, checks.Result{Checked: time.Now(), Pending: []string{"web: 1.27 -> 1.28", "api: 1.0 -> 1.1", "db: 16 -> 17"},
		Resources: []checks.Resource{{Name: "web", Type: "container", Detail: "nginx:1.27"}, {Name: "api", Type: "container", Detail: "example/api:1.0"}, {Name: "db", Type: "container", Detail: "postgres:16"}}})
	return h, id, h.csrf("/systems")
}

func batchOf(t *testing.T, h *harness, hdr string) []*jobs.Job {
	t.Helper()
	if !strings.HasPrefix(hdr, "/updates/") {
		t.Fatalf("no preview was made: %q", hdr)
	}
	js, err := h.st.JobsInBatch(strings.TrimPrefix(hdr, "/updates/"))
	if err != nil {
		t.Fatal(err)
	}
	return js
}

func count(js []*jobs.Job, k jobs.Kind) (n int) {
	for _, j := range js {
		if j.Kind == k {
			n++
		}
	}
	return
}

// One container picked makes exactly one container job, labelled with the container, and no OS job.
func TestOneContainerSelectedMakesOneContainerJob(t *testing.T) {
	h, id, tok := selectionHarness(t)
	c, _, hdr := h.post("/systems/"+itoa(id)+"/update", url.Values{"csrf": {tok}, "item": {"c:web"}})
	if c != 303 {
		t.Fatalf("status %d", c)
	}
	js := batchOf(t, h, hdr)
	if len(js) != 1 || count(js, jobs.KindContainer) != 1 || count(js, jobs.KindOS) != 0 {
		t.Fatalf("want one container job, got %d jobs", len(js))
	}
	if js[0].Label != "Update container web on Docker VM" {
		t.Errorf("label %q", js[0].Label)
	}
}

// "Update all pending" is a person asking: Manual and Auto containers are in; Never is left out with a
// reason and a way to include it for this run.
func TestUpdateAllIncludesManualAndOffersNever(t *testing.T) {
	h, id, tok := selectionHarness(t)
	_ = id
	c, body, hdr := h.post("/updates/pending", url.Values{"csrf": {tok}})
	if c != 303 {
		t.Fatalf("status %d: %.300s", c, body)
	}
	js := batchOf(t, h, hdr)
	names := map[string]bool{}
	for _, j := range js {
		names[j.Subject] = true
	}
	if !names["web"] || !names["api"] || names["db"] || len(js) != 2 {
		t.Fatalf("want web (Manual) and api (Auto) but not db (Never), got %v", names)
	}
	_, page, _ := h.get(hdr)
	if !strings.Contains(page, "switched off for this container") || !strings.Contains(page, "Allow Lighthouse to update it") || strings.Contains(page, "force=1") {
		t.Errorf("the skipped container needs a reason and a way to allow it, without the word policy: %.600s", page)
	}
	// the old per-run override is gone: a job would only fail its checks after it started
	c, _, hdr2 := h.get("/updates/start?sel=" + itoa(id) + "%3Ac%3Adb&force=1")
	if c == 303 && count(batchOf(t, h, hdr2), jobs.KindContainer) != 0 {
		t.Fatalf("a container that is switched off must not start (%d)", c)
	}
	if p := h.st.ContainerPolicy(id, "db", "postgres:16"); p != jobs.PolicyNever {
		t.Errorf("looking must not change the setting: %s", p)
	}
}

// A system row never silently means its operating system: a Docker system's button lists its containers,
// and the OS is only in the update when it is picked.
func TestHostRowMakesNoOSJobUnlessPicked(t *testing.T) {
	h, id, tok := selectionHarness(t)
	_, page, _ := h.get("/automation?view=updates")
	i := strings.Index(page, `data-key="`+itoa(id)+`"`)
	row := page[i : i+strings.Index(page[i:], "</tr>")]
	if !strings.Contains(row, "sel="+itoa(id)+":c:web") || strings.Contains(row, "start?sel="+itoa(id)+`"`) {
		t.Errorf("the system's own button must list its containers, not mean its operating system: %s", row)
	}
	// the top button posts the containers
	_, _, hdr := h.post("/systems/apply", url.Values{"csrf": {tok}, "op": {"update"}, "sel": {itoa(id) + ":c:web", itoa(id) + ":c:api"}})
	js := batchOf(t, h, hdr)
	if count(js, jobs.KindContainer) != 2 || count(js, jobs.KindOS) != 0 {
		t.Fatalf("containers only expected, got %d container %d os", count(js, jobs.KindContainer), count(js, jobs.KindOS))
	}
	// and the preview offers the operating system as an explicit extra, which then adds exactly one OS job
	_, preview, _ := h.get(hdr)
	if !strings.Contains(preview, "Also update the operating system of Docker VM") {
		t.Fatalf("the preview must offer the operating system: %.400s", preview)
	}
	c, _, hdr2 := h.get("/updates/start?from=" + strings.TrimPrefix(hdr, "/updates/") + "&sel=" + itoa(id) + "%3Ac%3Aweb&sel=" + itoa(id) + "%3Ac%3Aapi&sel=" + itoa(id))
	js2 := batchOf(t, h, hdr2)
	if c != 303 || count(js2, jobs.KindOS) != 1 || count(js2, jobs.KindContainer) != 2 {
		t.Fatalf("also-OS: %d container %d os", count(js2, jobs.KindContainer), count(js2, jobs.KindOS))
	}
	if len(h.batchPreviewJobs(hdr)) != 0 {
		t.Error("the replaced preview must be closed")
	}
}

func (h *harness) batchPreviewJobs(hdr string) []*jobs.Job {
	js, _ := h.st.JobsInBatch(strings.TrimPrefix(hdr, "/updates/"))
	var out []*jobs.Job
	for _, j := range js {
		if j.State == jobs.Preview {
			out = append(out, j)
		}
	}
	return out
}

// An app tile for a container with no update left shows no badge, even while its system has others.
func TestAppBadgeHiddenAtZero(t *testing.T) {
	h, id, _ := selectionHarness(t)
	h.st.SaveResult(id, checks.Result{Checked: time.Now(), Pending: []string{"api: 1.0 -> 1.1"}})
	_ = id
	_, body, _ := h.get("/")
	if strings.Contains(body, "Patch (0)") {
		t.Error("a badge with a count of 0 must be hidden")
	}
}

// Home Assistant and TrueNAS update themselves from their own pages: an apt-get job would never work there.
func TestNoPackageUpdateForAppliances(t *testing.T) {
	h := newHarness(t)
	h.login()
	for kind, cfg := range map[string]map[string]string{
		"homeassistant": {"url": "http://192.0.2.40:8123", "mode": "manual"},
		"truenas":       {"host": "192.0.2.30", "mode": "manual"},
	} {
		id, _ := h.st.CreateTarget(kind, kind, cfg)
		h.st.SaveResult(id, checks.Result{Checked: time.Now(), Pending: []string{"Core 1 -> 2"}})
		_, body, loc := h.get("/updates/start?sel=" + itoa(id))
		if loc != "" || strings.Contains(body, "apt-get") || !strings.Contains(body, "from its own page") {
			t.Errorf("%s: the dialog must say where to update it, and offer no job (went to %q)", kind, loc)
		}
	}
}
