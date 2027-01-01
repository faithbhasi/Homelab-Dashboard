package checks

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

const foundJSON = `[
 {"Id":"a1","Names":["/plex"],"Image":"plex:1","State":"running","Labels":{"com.docker.compose.project":"media"},
  "HostConfig":{"NetworkMode":"media_default"},"Ports":[{"IP":"0.0.0.0","PrivatePort":32400,"PublicPort":32400,"Type":"tcp"},{"IP":"::","PrivatePort":32400,"PublicPort":32400,"Type":"tcp"},{"IP":"0.0.0.0","PrivatePort":1900,"PublicPort":1900,"Type":"udp"}],
  "NetworkSettings":{"Networks":{"media_default":{"IPAddress":"172.18.0.4","NetworkID":"n1"}}}},
 {"Id":"a2","Names":["/pihole"],"Image":"pihole:1","State":"running","Labels":{},"HostConfig":{"NetworkMode":"lan"},"Ports":[{"PrivatePort":80,"Type":"tcp"},{"PrivatePort":53,"Type":"udp"}],
  "NetworkSettings":{"Networks":{"lan":{"IPAddress":"192.0.2.53","NetworkID":"n2"}}}},
 {"Id":"a3","Names":["/hass"],"Image":"hass:1","State":"running","HostConfig":{"NetworkMode":"host"},"NetworkSettings":{"Networks":{"host":{"IPAddress":""}}}},
 {"Id":"a4","Names":["/db"],"Image":"postgres:16","State":"exited","Labels":{"com.docker.compose.project":"media"},"HostConfig":{"NetworkMode":"media_default"},"Ports":[{"PrivatePort":5432,"Type":"tcp"}],
  "NetworkSettings":{"Networks":{"media_default":{"IPAddress":"172.18.0.5","NetworkID":"n1"}}}},
 {"Id":"a5","Names":["/admin"],"Image":"admin:1","State":"running","HostConfig":{"NetworkMode":"bridge"},"Ports":[{"IP":"127.0.0.1","PrivatePort":80,"PublicPort":8081,"Type":"tcp"},{"IP":"192.0.2.99","PrivatePort":443,"PublicPort":8443,"Type":"tcp"}],
  "NetworkSettings":{"Networks":{"bridge":{"IPAddress":"172.17.0.2","NetworkID":"n0"}}}}]`

func foundProxy(t *testing.T, networks string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/containers/json"):
			w.Write([]byte(foundJSON))
		case r.URL.Path == "/networks" && networks != "":
			w.Write([]byte(networks))
		default:
			w.WriteHeader(403)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestDockerFoundLinks(t *testing.T) {
	want := map[string][]string{
		"plex":   {"http://192.0.2.20:32400"}, // published: the host's address and the public port, never the container's own
		"pihole": {"http://192.0.2.53"},       // its own address on the home network
		"hass":   nil,                         // host networking: unknown
		"db":     nil,                         // nothing published
		"admin":  {"https://192.0.2.99:8443"}, // bound to one address; the loopback-only port is no use to a browser
	}
	for name, nets := range map[string]string{
		"networks readable": `[{"Id":"n1","Driver":"bridge"},{"Id":"n2","Driver":"macvlan"},{"Id":"n0","Driver":"bridge"}]`,
		"networks blocked":  "", // most proxies: an address in the host's own network is on the home network
	} {
		fs, err := DockerFound(context.Background(), http.DefaultClient, foundProxy(t, nets), "192.0.2.20")
		if err != nil || len(fs) != 5 {
			t.Fatalf("%s: %d found, %v", name, len(fs), err)
		}
		for _, f := range fs {
			if !reflect.DeepEqual(f.Links, want[f.Key]) {
				t.Errorf("%s: %s links = %v, want %v", name, f.Key, f.Links, want[f.Key])
			}
		}
	}
	fs, _ := DockerFound(context.Background(), http.DefaultClient, foundProxy(t, ""), "")
	for _, f := range fs {
		if f.Key == "plex" && (f.Links != nil || f.Project != "media" || f.Kind != "container" || f.State != "running" || f.Image != "plex:1") {
			t.Errorf("without a host address there is no link, but the rest is known: %+v", f)
		}
	}
}

func TestWebPageProbe(t *testing.T) {
	h := func(code int, ct, loc string) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", ct)
			if loc != "" {
				w.Header().Set("Location", loc)
			}
			w.WriteHeader(code)
		}))
		t.Cleanup(s.Close)
		return s.URL
	}
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Content-Type", "text/html") }))
	t.Cleanup(tls.Close)
	page, api := h(200, "text/html; charset=utf-8", ""), h(404, "application/json", "")
	login := h(302, "", "/login")
	plainTLS := "http://" + strings.TrimPrefix(tls.URL, "https://")
	for _, c := range []struct{ in, want string }{{page, page}, {login, login}, {api, ""}, {plainTLS, tls.URL}, {"http://127.0.0.1:1", ""}} {
		if got, _ := WebPage(context.Background(), []string{c.in}); got != c.want {
			t.Errorf("WebPage(%s) = %q, want %q", c.in, got, c.want)
		}
	}
	if got, _ := WebPage(context.Background(), []string{api, page}); got != page {
		t.Errorf("several ports: the one that is a page wins, got %q", got)
	}
}

// An address that never answers is asked once, not again over TLS: every check waits for this.
func TestWebPageGivesUpOnASilentAddress(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	start := time.Now()
	if got, _ := WebPage(context.Background(), []string{"http://" + l.Addr().String()}); got != "" {
		t.Errorf("found a page: %q", got)
	}
	if d := time.Since(start); d > 6*time.Second {
		t.Errorf("waited %s for an address that never answers", d.Round(time.Second))
	}
}

// A container with its own address on the home network cannot be reached from its own Docker host (macvlan).
func TestAnAddressOnlyOthersCanReachIsGuessed(t *testing.T) {
	was := webClient
	defer func() { webClient = was }()
	refuse := ""
	webClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == refuse {
			return nil, syscall.ECONNREFUSED
		}
		return nil, &net.OpError{Op: "dial", Err: syscall.EHOSTUNREACH}
	})}
	dns := []string{"http://192.0.2.20", "http://192.0.2.20:3000", "http://192.0.2.20:53", "https://192.0.2.20"}
	if got, seen := WebPage(context.Background(), dns); got != dns[0] || seen {
		t.Errorf("got %q seen %v", got, seen)
	}
	if got, _ := WebPage(context.Background(), dns[1:]); got != "" {
		t.Errorf("without port 80 nothing says that it has a page: %q", got)
	}
	over, cancel := context.WithCancel(context.Background())
	cancel()
	if got, _ := WebPage(over, dns); got != "" {
		t.Errorf("no time was left to ask, so nothing is known: %q", got)
	}
	refuse = "192.0.2.20:53"
	if got, _ := WebPage(context.Background(), dns); got != "" {
		t.Errorf("the address can be reached, so a page would have answered: %q", got)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
