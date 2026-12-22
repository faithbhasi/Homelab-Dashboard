package checks

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRegistryErrorsAreShortAndPlain(t *testing.T) {
	raw := errors.New(`digest: GET https://ghcr.io/token?scope=repository%3Afaithbhasi%2Flighthouse%3Apull&service=ghcr.io: DENIED: requested access to the resource is denied`)
	got := PlainRegistryError(raw)
	if strings.Contains(got, "http") || strings.Contains(got, "scope=") || strings.Contains(got, "DENIED") || len(got) > 160 {
		t.Errorf("not plain: %q", got)
	}
	if !strings.Contains(got, "refused") || !strings.Contains(got, "Registry logins") {
		t.Errorf("should say what to do: %q", got)
	}
	for in, want := range map[string]string{"toomanyrequests: slow down": "rate limit", "dial tcp: lookup x: no such host": "could not be reached", "weird": "could not use"} {
		if g := PlainRegistryError(errors.New(in)); !strings.Contains(g, want) {
			t.Errorf("%q -> %q lacks %q", in, g, want)
		}
	}
	if !refused(raw) || refused(errors.New("timeout")) {
		t.Error("refused must tell a registry's no from other errors")
	}
}

func TestLighthousesOwnUnpublishedImageIsBuiltLocally(t *testing.T) {
	old := DigestFn
	t.Cleanup(func() { DigestFn = old })
	DigestFn = func(_ context.Context, ref string) (string, error) {
		return "", errors.New("GET https://ghcr.io/token?scope=repository%3Afaithbhasi%2Flighthouse%3Apull: DENIED: requested access to the resource is denied")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"Id":"aaaaaaaaaaaaaaaa","Names":["/lighthouse"],"Image":"ghcr.io/faithbhasi/lighthouse:latest","ImageID":"sha256:i1","State":"running"},
		 {"Id":"bbbbbbbbbbbbbbbb","Names":["/other"],"Image":"ghcr.io/someone/private:1","ImageID":"sha256:i2","State":"running"}]`))
	})
	mux.HandleFunc("/info", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"MemTotal":1,"NCPU":1}`)) })
	mux.HandleFunc("/images/", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"RepoDigests":["x/y@sha256:OLD"]}`))
	})
	s := httptest.NewServer(mux)
	defer s.Close()
	r := Docker(context.Background(), s.Client(), s.URL, DockerOpts{})
	joined := strings.Join(r.Notes, "\n")
	if !strings.Contains(joined, "lighthouse: ghcr.io/faithbhasi/lighthouse:latest is "+BuiltLocallyMark) {
		t.Errorf("Lighthouse's own image must read as built locally:\n%s", joined)
	}
	if !strings.Contains(joined, "other: could not check ghcr.io/someone/private:1: the registry refused access") || strings.Contains(joined, "DENIED") {
		t.Errorf("another denied image is a failed check, in plain words:\n%s", joined)
	}
}

func TestOldStoredNotesAreShownInPlainWords(t *testing.T) {
	raw := "could not check ghcr.io/faithbhasi/lighthouse:latest: digest: GET https://ghcr.io/token?scope=x: DENIED: requested access to the resource is denied"
	got := NormalizeNotes([]string{
		"lighthouse: " + raw,
		"other: could not check ghcr.io/someone/private:1: digest: GET https://ghcr.io/token?scope=x: DENIED: requested access",
		"web: could not check nginx:latest: the registry refused access. The image may be private.",
		"db: runs an image that is no longer tagged",
	})
	if !strings.Contains(got[0], "is "+BuiltLocallyMark) || strings.Contains(got[0], "DENIED") {
		t.Errorf("own image: %q", got[0])
	}
	if !strings.Contains(got[1], "the registry refused access") || strings.Contains(got[1], "http") {
		t.Errorf("other image: %q", got[1])
	}
	if got[2] != "web: could not check nginx:latest: the registry refused access. The image may be private." || got[3] != "db: runs an image that is no longer tagged" {
		t.Errorf("new notes changed: %q %q", got[2], got[3])
	}
}
