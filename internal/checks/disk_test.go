package checks

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDiskOfContainersAndTheirMachine(t *testing.T) {
	sized := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/json" {
			w.WriteHeader(403)
			return
		}
		size := ""
		if r.URL.Query().Get("size") == "1" {
			sized++
			size = `,"SizeRootFs":5000000`
		}
		w.Write([]byte(`[{"Id":"a","Names":["/lighthouse"],"Image":"sha256:1","State":"running"` + size + `},{"Id":"b","Names":["/db"],"Image":"sha256:2","State":"exited"` + size + `}]`))
	}))
	defer s.Close()
	r := Docker(context.Background(), s.Client(), s.URL, DockerOpts{Stats: true})
	for _, x := range r.Resources {
		if x.DiskUsed != 5000000 || x.DiskMax == 0 || x.HostDisk == 0 || x.HostDisk > x.DiskMax {
			t.Errorf("%+v", x)
		}
	}
	if live := Docker(WithLive(context.Background()), s.Client(), s.URL, DockerOpts{Stats: true}); sized != 1 || len(live.Resources) != 2 || live.Resources[0].DiskMax == 0 {
		t.Errorf("a live poll must not make Docker add up sizes (%d): %+v", sized, live.Resources)
	}
	// on another machine Lighthouse cannot see the disk
	if used, all := selfDisk([]dockerContainer{{Names: []string{"/web"}}}); used != 0 || all != 0 {
		t.Error("the disk of the wrong machine")
	}
}
