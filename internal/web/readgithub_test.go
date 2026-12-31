package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/store"
)

func TestACheckAsksGitHubAboutAContainerBuiltHere(t *testing.T) {
	e := newWhenEnv(t, "manual", flowCfg)
	one, two := strings.Repeat("1", 40), strings.Repeat("2", 40)
	head, code, asked := one, 200, 0
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.URL.Path != "/repos/example/web/commits/heads/main" || r.Header.Get("Authorization") != "" {
			t.Errorf("asked %s", r.URL.Path)
		}
		w.WriteHeader(code)
		w.Write([]byte(head))
	}))
	defer gh.Close()
	defer func(v string) { checks.GitHubAPI = v }(checks.GitHubAPI)
	checks.GitHubAPI = gh.URL
	tg, _ := e.h.st.Target(e.id)
	id := itoa(e.id)
	look := func(pending, note, button string) {
		t.Helper()
		res := checks.Result{Checked: time.Now(), FoundAll: true, Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}},
			Notes: []string{"web: web:local is " + checks.BuiltLocallyMark + " (no registry image to compare), so it is not checked"}}
		e.h.srv.readGitHub(context.Background(), tg, &res)
		if got := strings.Join(res.Pending, "|"); got != pending {
			t.Errorf("pending %q, want %q", got, pending)
		}
		if got := strings.Join(res.Notes, "|"); !strings.Contains(got, note) || note == "" && got != "" {
			t.Errorf("notes %q, want %q", got, note)
		}
		e.h.st.SaveResult(e.id, res)
		_, b, _ := e.h.get("/systems/" + id + "/details?sel=" + id + ":c:web")
		if has(t, b, ">"+button+"<"); len(e.cmds) != 0 {
			t.Errorf("a check signed in to the machine: %v", e.cmds)
		}
	}
	look("", checks.BuiltLocallyMark, "Update now") // never updated from here: nothing to compare yet
	if asked != 0 {
		t.Fatal("asked GitHub about a container it knows nothing of")
	}
	key := store.GitPrefix + id + ":web"
	e.h.st.SetSetting(key, "sha256:"+strings.Repeat("a", 64)+" example/web main "+one)
	look("", "", "Check for updates")
	head = two
	look("web: newer code on GitHub (1111111 -> 2222222)", "", "Update now")
	code = 404 // a private repository
	look("", checks.BuiltLocallyMark, "Update now")
	code = 403
	look("", "could not check for newer code", "Check for updates")
	code, asked = 200, 0
	e.h.st.SetSetting(key, "sha256:"+strings.Repeat("c", 64)+" example/web main "+one)
	look("", checks.BuiltLocallyMark, "Update now") // built again by hand
	if asked != 0 {
		t.Error("compared a build it does not know")
	}
	_, page, _ := e.h.get(e.preview(t, map[string][]string{"item": {"c:web"}}))
	has(t, page, "pull --ff-only", "build --pull web", "Built on this machine")
	e.h.st.DeleteTarget(e.id)
	if e.h.st.Setting(key, "") != "" {
		t.Error("a removed system leaves its record to the next one")
	}
}
