package checks

import (
	"slices"
	"testing"
)

func TestOffIsNotFailed(t *testing.T) {
	for _, c := range []struct {
		r    Resource
		want bool
	}{
		{Resource{Status: "exited"}, true}, {Resource{Status: "stopped"}, true}, {Resource{Status: "created"}, true}, {Resource{Status: "paused"}, true},
		{Resource{Status: "exited", Failed: "exited with code 1"}, false}, {Resource{Status: "running"}, false}, {Resource{Status: "offline"}, false}, {Resource{Status: "unknown"}, false},
	} {
		if c.r.Off() != c.want {
			t.Errorf("%+v", c.r)
		}
	}
}

func TestLinesOfOffContainersDoNotApply(t *testing.T) {
	got := Applying([]string{"web: a", "db: b", "job: c", "openssl 1 -> 2"}, []Resource{{Name: "web", Type: "container", Status: "running"},
		{Name: "db", Type: "container", Status: "exited"}, {Name: "job", Type: "container", Status: "exited", Failed: "exited with code 1"}})
	if !slices.Equal(got, []string{"web: a", "job: c", "openssl 1 -> 2"}) {
		t.Error(got)
	}
}

// Docker reports the memory of the whole machine as the limit of a container that has none.
func TestAContainerWithoutALimitStillShowsItsMemory(t *testing.T) {
	for _, limit := range []uint64{8 << 30, 9 << 30} {
		st := &dockerStats{}
		st.MemoryStats.Usage, st.MemoryStats.Limit = 1<<30, limit
		if r := containerResource(dockerContainer{State: "running"}, st, 8<<30); r.MemUsed != 1<<30 || r.MemMax != 8<<30 || r.HostMem != 8<<30 {
			t.Errorf("%d: %d of %d", limit, r.MemUsed, r.MemMax)
		}
	}
}
