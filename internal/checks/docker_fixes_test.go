package checks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Two containers can run the same tag from different images: one recreated after a pull, one not.
// Each is judged on its own image, and a container whose tag moved on is called out.
func TestDockerJudgesEachImageAndFlagsRepulledOnes(t *testing.T) {
	fakeRegistry(t)
	tagCache = map[string]cachedTags{}
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[
		 {"Id":"aaaaaaaaaaaaaaaa","Names":["/adguard-new"],"Image":"adguard/adguardhome:latest","ImageID":"sha256:i1","State":"running"},
		 {"Id":"bbbbbbbbbbbbbbbb","Names":["/adguard-old"],"Image":"adguard/adguardhome:latest","ImageID":"sha256:i2","State":"running"},
		 {"Id":"cc","Names":["/stale"],"Image":"sha256:deadbeef","ImageID":"sha256:i4","State":"running"},
		 {"Id":"dddddddddddddddd","Names":["/private"],"Image":"registry.local/app:latest","ImageID":"sha256:i5","State":"running"}]`))
	})
	mux.HandleFunc("/images/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/images/sha256:"), "/json")
		d := map[string]string{"i1": "adguard/adguardhome@sha256:NEW", "i2": "adguard/adguardhome@sha256:OLD"}[id]
		json.NewEncoder(w).Encode(map[string]any{"RepoDigests": []string{d}})
	})
	s := httptest.NewServer(mux)
	defer s.Close()
	r := Docker(context.Background(), s.Client(), s.URL, DockerOpts{})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if len(r.Pending) != 1 || !strings.HasPrefix(r.Pending[0], "adguard-old: ") {
		t.Fatalf("only the container on the old image is behind, got %q", r.Pending)
	}
	notes := strings.Join(r.Notes, "\n")
	if !strings.Contains(notes, "stale: runs an image that is no longer tagged") {
		t.Errorf("a container whose tag moved on must be flagged:\n%s", notes)
	}
	if !r.Partial {
		t.Error("a registry that could not be reached makes the result partial")
	}
}

// An image built or loaded on the host has no registry, so it is not checked and not an error.
// An image that could not be inspected is unknown, which is a partial result, not a clean one.
func TestDockerSkipsLocalImagesButNotUnreadableOnes(t *testing.T) {
	fakeRegistry(t)
	tagCache = map[string]cachedTags{}
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[
		 {"Id":"aaaaaaaaaaaaaaaa","Names":["/updmon"],"Image":"updmon:local","ImageID":"sha256:l1","State":"running"},
		 {"Id":"bbbbbbbbbbbbbbbb","Names":["/broken"],"Image":"adguard/adguardhome:latest","ImageID":"sha256:l2","State":"running"}]`))
	})
	mux.HandleFunc("/images/", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "l2") {
			http.Error(w, "boom", 500)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"RepoDigests": []string{}})
	})
	s := httptest.NewServer(mux)
	defer s.Close()
	r := Docker(context.Background(), s.Client(), s.URL, DockerOpts{})
	notes := strings.Join(r.Notes, "\n")
	if strings.Contains(notes, "updmon: updmon:local could not") || !strings.Contains(notes, "updmon: updmon:local is built locally") {
		t.Errorf("a local image is noted as built locally, never as a failed check:\n%s", notes)
	}
	if !strings.Contains(notes, "broken: could not inspect") || !r.Partial {
		t.Errorf("an unreadable image must be flagged and make the result partial:\n%s", notes)
	}
}

func TestDockerSaysWhenANamespacedImageHasNoRegistryDigest(t *testing.T) {
	fakeRegistry(t)
	tagCache = map[string]cachedTags{}
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"Id":"aaaaaaaaaaaaaaaa","Names":["/app"],"Image":"ghcr.io/foo/bar:latest","ImageID":"sha256:z1","State":"running"}]`))
	})
	mux.HandleFunc("/images/", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"RepoDigests": []string{}})
	})
	s := httptest.NewServer(mux)
	defer s.Close()
	r := Docker(context.Background(), s.Client(), s.URL, DockerOpts{})
	if !strings.Contains(strings.Join(r.Notes, "\n"), "app: ghcr.io/foo/bar:latest is built locally") {
		t.Errorf("the skip must be visible: %q", r.Notes)
	}
}
