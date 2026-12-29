// Package e2e runs the real binary against fake Proxmox, TrueNAS, Home Assistant, Docker,
// SSH and webhook servers, and drives it the way a browser would.
package e2e

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
)

var binPath string

func TestMain(m *testing.M) {
	flag.Parse()
	if testing.Short() {
		os.Exit(m.Run())
	}
	dir, _ := os.MkdirTemp("", "updmon-e2e")
	binPath = filepath.Join(dir, "updmon")
	cmd := exec.Command("go", "build", "-o", binPath, "../cmd/updmon")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build failed: %v\n%s", err, out)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// ---- the app under test

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type app struct {
	t        *testing.T
	dataDir  string
	addr     string
	env      []string
	cmd      *exec.Cmd
	log      *syncBuf
	allLogs  []string
	c        *http.Client
	base     string
	waitDone chan error
}

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func newApp(t *testing.T) *app {
	a := &app{t: t, dataDir: t.TempDir(), addr: freeAddr(t)}
	a.base = "https://" + a.addr
	jar, _ := cookiejar.New(nil)
	a.c = &http.Client{Jar: jar, Timeout: 30 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, // the browser's one-off warning on a self-signed certificate
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return a
}

func (a *app) environ(extra ...string) []string {
	return append([]string{"PATH=" + os.Getenv("PATH"), "UPDMON_DATA=" + a.dataDir, "UPDMON_ADDR=" + a.addr, "UPDMON_SETUP_CODE=e2e-setup-code-123"}, extra...)
}

func (a *app) start(extra ...string) {
	a.t.Helper()
	a.env = a.environ(extra...)
	a.log = &syncBuf{}
	a.cmd = exec.Command(binPath)
	a.cmd.Env = a.env
	a.cmd.Stdout, a.cmd.Stderr = a.log, a.log
	if err := a.cmd.Start(); err != nil {
		a.t.Fatal(err)
	}
	a.waitDone = make(chan error, 1)
	go func() { a.waitDone <- a.cmd.Wait() }()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := a.c.Get(a.base + "/healthz"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	a.t.Fatalf("app did not come up:\n%s", a.log.String())
}

// stop sends SIGTERM and requires a clean, prompt exit.
func (a *app) stop() {
	a.t.Helper()
	a.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-a.waitDone:
		if err != nil {
			a.t.Errorf("unclean exit: %v\n%s", err, a.log.String())
		}
	case <-time.After(10 * time.Second):
		a.cmd.Process.Kill()
		a.t.Fatalf("did not stop within 10s of SIGTERM")
	}
	a.allLogs = append(a.allLogs, a.log.String())
}

func (a *app) rssKB() int {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", a.cmd.Process.Pid))
	m := regexp.MustCompile(`VmHWM:\s+(\d+)`).FindSubmatch(b)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}

// ---- browser-ish helpers

type page struct {
	code int
	body string
	loc  string
}

func (a *app) do(req *http.Request) page {
	a.t.Helper()
	resp, err := a.c.Do(req)
	if err != nil {
		a.t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return page{resp.StatusCode, string(b), resp.Header.Get("Location")}
}

func (a *app) get(path string) page {
	req, _ := http.NewRequest("GET", a.base+path, nil)
	return a.do(req)
}

func (a *app) post(path string, v url.Values) page {
	req, _ := http.NewRequest("POST", a.base+path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return a.do(req)
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func (a *app) csrf(path string) string {
	p := a.get(path)
	m := csrfRe.FindStringSubmatch(p.body)
	if m == nil {
		a.t.Fatalf("no csrf token on %s (status %d)", path, p.code)
	}
	return m[1]
}

func field(body, name string) string {
	m := regexp.MustCompile(`name="` + name + `" value="([^"]*)"`).FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return html.UnescapeString(m[1])
}

func (a *app) waitFor(what string, d time.Duration, f func() bool) {
	a.t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if f() {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	a.t.Fatalf("timed out waiting for %s\nlog:\n%s", what, a.log.String())
}

// scan presses "Check now" and waits until the run has finished.
func (a *app) scan() {
	a.t.Helper()
	tok := a.csrf("/")
	idle := func(what string) {
		a.waitFor(what, 30*time.Second, func() bool { return !strings.Contains(a.get("/").body, "Checking…</button>") })
	}
	// A new system's own baseline scan may still be running (or start between the wait and the click). The click is then
	// answered "busy" and checks nothing, so wait for that scan and ask again until our full scan was really started.
	for try := 0; try < 10; try++ {
		idle("no scan running")
		p := a.post("/scan", url.Values{"csrf": {tok}})
		if !strings.Contains(p.loc, "scan-busy") {
			idle("scan to finish")
			return
		}
	}
	a.t.Fatal("a full scan could not be started: a scan was always already running")
}

const (
	adminPW   = "correct horse battery staple e2e"
	pveSecret = "pve-secret-aaaaaaaaaaaaaaaaaaaaa"
	tnKey     = "1-truenas-api-key-bbbbbbbbbbbbbbbbbb"
	haToken   = "ha-long-lived-token-cccccccccccccccccc"
)

var totpSecret []byte
var backupCodes []string

func TestEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end test builds and runs the real binary")
	}
	totpSecret, backupCodes = nil, nil // the package keeps these between steps; clear them so -count=3 starts clean
	w := newWorld(t)
	w.pveToken = "updmon@pve!monitor=" + pveSecret
	w.tnKey = tnKey
	w.haToken = haToken
	w.lin.handler = func(cmd string) (string, byte) {
		switch {
		case strings.Contains(cmd, "apt list"):
			return "Listing...\ndocker-ce/bookworm 5:28.3.0-1 amd64 [upgradable from: 5:28.2.2-1]\ntailscale/stable 1.90.1 amd64 [upgradable from: 1.88.0]\n", 0
		case strings.Contains(cmd, "reboot-required"):
			return "", 1
		case strings.Contains(cmd, "df -P"):
			return "/dev/sda1 100000000000 40000000000 60000000000 40% /\n", 0
		case strings.Contains(cmd, "meminfo"):
			return "8000000\n6000000\n", 0
		case strings.Contains(cmd, "/proc/uptime"):
			return "86400\n", 0
		}
		return "", 0
	}
	w.admin.handler = func(cmd string) (string, byte) {
		switch {
		case strings.Contains(cmd, "command -v systemd-run"):
			return "ok\n", 0
		case strings.Contains(cmd, "list-timers"):
			m := regexp.MustCompile(`updmon-[0-9a-f]{8}`).FindString(cmd)
			return "Sun 01:00 29min - - " + m + ".timer " + m + ".service\n", 0
		case strings.Contains(cmd, "docker info"):
			return "true\n", 0
		case strings.Contains(cmd, "'df'"):
			return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 100000000 5000000 95000000 5% /\n", 0
		}
		return "", 0
	}

	a := newApp(t)
	ok := func(name string, f func(t *testing.T)) {
		if t.Failed() {
			return
		}
		t.Run(name, f)
	}

	ok("start, health check and headers", func(t *testing.T) {
		a.start()
		hc := exec.Command(binPath, "-healthcheck")
		hc.Env = a.env
		if out, err := hc.CombinedOutput(); err != nil {
			t.Fatalf("-healthcheck failed: %v %s", err, out)
		}
		resp, _ := a.c.Get(a.base + "/login")
		resp.Body.Close()
		for _, h := range []string{"Content-Security-Policy", "Strict-Transport-Security", "X-Frame-Options", "X-Content-Type-Options", "Referrer-Policy"} {
			if resp.Header.Get(h) == "" {
				t.Errorf("missing header %s over HTTPS", h)
			}
		}
		if p := a.get("/"); p.code != 303 || p.loc != "/setup" {
			t.Fatalf("fresh install should send / to /setup, got %d %q", p.code, p.loc)
		}
		if !strings.Contains(a.log.String(), "e2e-setup-code-123") {
			t.Error("setup code not printed to the log")
		}
	})

	ok("first-run setup, authenticator, backup codes", func(t *testing.T) {
		if p := a.post("/setup", url.Values{"code": {"wrong"}, "username": {"admin"}, "password": {adminPW}, "confirm": {adminPW}}); p.code != 400 {
			t.Fatalf("wrong setup code: %d", p.code)
		}
		if p := a.post("/setup", url.Values{"code": {"e2e-setup-code-123"}, "username": {"admin"}, "password": {"short"}, "confirm": {"short"}}); p.code != 400 {
			t.Fatalf("weak password accepted: %d", p.code)
		}
		p := a.post("/setup", url.Values{"code": {"e2e-setup-code-123"}, "username": {"admin"}, "password": {adminPW}, "confirm": {adminPW}})
		if p.code != 303 || p.loc != "/totp/setup" {
			t.Fatalf("setup: %d %q", p.code, p.loc)
		}
		pg := a.get("/totp/setup")
		if !strings.Contains(pg.body, "data:image/png;base64,") {
			t.Fatal("no QR code")
		}
		m := regexp.MustCompile(`class="secretkey">([^<]+)<`).FindStringSubmatch(pg.body)
		if m == nil {
			t.Fatal("no manual key")
		}
		sec, err := auth.DecodeTOTPSecret(strings.ReplaceAll(strings.TrimSpace(m[1]), " ", ""))
		if err != nil {
			t.Fatal(err)
		}
		totpSecret = sec
		tok := csrfRe.FindStringSubmatch(pg.body)[1]
		done := a.post("/totp/setup", url.Values{"csrf": {tok}, "code": {auth.TOTP(sec, time.Now().Unix(), 6)}})
		for _, c := range regexp.MustCompile(`<code>([A-Za-z0-9-]+)</code>`).FindAllStringSubmatch(done.body, -1) {
			backupCodes = append(backupCodes, c[1])
		}
		if len(backupCodes) != 10 {
			t.Fatalf("want 10 backup codes, got %d", len(backupCodes))
		}
		// the setup door closes once an administrator exists
		if p := a.post("/setup", url.Values{"code": {"e2e-setup-code-123"}, "username": {"intruder"}, "password": {adminPW}, "confirm": {adminPW}}); p.code != 303 || p.loc != "/login" {
			t.Fatalf("setup must be closed after the first user: %d %q", p.code, p.loc)
		}
	})

	login := func(t *testing.T, second func() string) {
		tok := a.csrf("/")
		a.post("/logout", url.Values{"csrf": {tok}})
		if p := a.get("/"); p.loc != "/login" {
			t.Fatalf("signed out should redirect to /login, got %q", p.loc)
		}
		if p := a.post("/login", url.Values{"username": {"admin"}, "password": {adminPW}}); p.loc != "/login/second" {
			t.Fatalf("password step: %d %q", p.code, p.loc)
		}
		if p := a.get("/"); p.code != 303 {
			t.Fatal("dashboard reachable after password only")
		}
		tok = a.csrf("/login/second")
		if p := a.post("/login/second", url.Values{"csrf": {tok}, "code": {second()}}); p.loc != "/" {
			t.Fatalf("second check: %d %q", p.code, p.loc)
		}
	}

	ok("sign in with password and authenticator code", func(t *testing.T) {
		login(t, func() string { return auth.TOTP(totpSecret, time.Now().Unix()+30, 6) })
		if !strings.Contains(a.get("/").body, "Add your first system") {
			t.Fatal("empty overview should invite adding a system")
		}
	})

	sysID := map[string]string{}
	add := func(t *testing.T, kind string, v url.Values, wantBanner string) {
		tok := a.csrf("/systems/new?kind=" + kind)
		v.Set("csrf", tok)
		v.Set("kind", kind)
		v.Set("action", "save")
		p := a.post("/systems/new", v)
		if p.code != 200 || !strings.Contains(p.body, wantBanner) {
			t.Fatalf("add %s: %d\n%s", kind, p.code, banner(p.body))
		}
		for _, s := range strings.Split(a.get("/systems").body, `href="/systems/`)[1:] {
			if i := strings.Index(s, `"`); i > 0 {
				sysID[v.Get("name")] = s[:i]
			}
		}
	}

	ok("add Proxmox (fetch and pin certificate)", func(t *testing.T) {
		tok := a.csrf("/systems/new?kind=proxmox")
		base := url.Values{"csrf": {tok}, "kind": {"proxmox"}, "name": {"Proxmox"}, "url": {w.pve.URL}, "node": {"homelab"}, "token_id": {"updmon@pve!monitor"}}
		fetch := url.Values{}
		for k, v := range base {
			fetch[k] = v
		}
		fetch.Set("action", "fetch")
		p := a.post("/systems/new", fetch)
		if got := field(p.body, "tls_pin"); got != w.tlsFP(w.pve) {
			t.Fatalf("fetched pin %q, want %q\n%s", got, w.tlsFP(w.pve), banner(p.body))
		}
		base.Set("tls_pin", field(p.body, "tls_pin"))
		base.Set("secret", pveSecret)
		add(t, "proxmox", base, "2 updates waiting")
	})
	ok("a wrong pin is refused (no silent trust)", func(t *testing.T) {
		tok := a.csrf("/systems/new?kind=proxmox")
		p := a.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"proxmox"}, "name": {"BadPin"}, "url": {w.pve.URL}, "node": {"homelab"}, "token_id": {"updmon@pve!monitor"},
			"tls_pin": {strings.Repeat("0", 64)}, "secret": {pveSecret}, "action": {"save"}})
		if !strings.Contains(p.body, "connection test failed") {
			t.Fatalf("a wrong certificate pin must fail the test: %s", banner(p.body))
		}
		a.post("/systems/"+idOf(a, "BadPin")+"/delete", url.Values{"csrf": {tok}})
	})
	ok("add TrueNAS", func(t *testing.T) {
		tok := a.csrf("/systems/new?kind=truenas")
		p := a.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"truenas"}, "name": {"TrueNAS"}, "host": {w.hostPort(w.tn)}, "action": {"fetch"}})
		add(t, "truenas", url.Values{"name": {"TrueNAS"}, "host": {w.hostPort(w.tn)}, "tls_pin": {field(p.body, "tls_pin")}, "secret": {tnKey}}, "1 update waiting")
	})
	ok("add Home Assistant", func(t *testing.T) {
		add(t, "homeassistant", url.Values{"name": {"Home Assistant"}, "url": {w.ha.URL}, "secret": {haToken}}, "1 update waiting")
	})
	ok("add Linux host (scan host key, key auth)", func(t *testing.T) {
		tok := a.csrf("/systems/new?kind=linux")
		p := a.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"linux"}, "name": {"Docker VM OS"}, "addr": {w.lin.Addr}, "user": {"updmon"}, "action": {"fetch"}})
		hk := field(p.body, "host_key")
		if hk == "" || !strings.Contains(html.UnescapeString(p.body), w.lin.HostFP) {
			t.Fatalf("host key scan: %s", banner(p.body))
		}
		// a passphrase-protected or malformed key is refused
		bad := a.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"linux"}, "name": {"Docker VM OS"}, "addr": {w.lin.Addr}, "user": {"updmon"}, "host_key": {hk},
			"secret": {"this is not a private key but it is long enough"}, "action": {"save"}})
		if bad.code != 400 {
			t.Fatalf("garbage key accepted: %d", bad.code)
		}
		add(t, "linux", url.Values{"name": {"Docker VM OS"}, "addr": {w.lin.Addr}, "user": {"updmon"}, "host_key": {hk}, "secret": {w.lin.ClientPEM}}, "2 updates waiting")
	})
	ok("add Docker via socket proxy and registry", func(t *testing.T) {
		add(t, "docker", url.Values{"name": {"Docker"}, "url": {w.docker.URL}, "stats": {"1"}}, "1 update waiting")
	})

	ok("first scan is a silent baseline; overview shows everything", func(t *testing.T) {
		a.scan()
		p := a.get("/systems")
		for _, want := range []string{"Proxmox", "TrueNAS", "Home Assistant", "Docker VM OS", "Docker", "libc6", "25.10.2", "HA Core", "tailscale 1.88.0 -&gt; 1.90.1", "myapp", "truenas (102)", "tailscale (103)"} {
			if !strings.Contains(p.body, want) {
				t.Errorf("systems page missing %q", want)
			}
		}
		d := regexp.MustCompile(`/systems/\d+/details\?sel=\d+"><b class="nmt">TrueNAS`).FindString(p.body)
		if d, _, _ = strings.Cut(d, `"`); !strings.Contains(a.get(d).body, "tank") {
			t.Errorf("the details of TrueNAS lack its pool (%s)", d)
		}
		if o := a.get("/"); !strings.Contains(o.body, `<b>5</b> updates waiting</a>`) {
			t.Errorf("expected 5 systems with updates in the summary\n--- overview text:\n%s\n--- systems text:\n%s", plainText(o.body, 1500), tail(plainText(p.body, 100000), 300)+"\n--- audit log:\n"+plainText(a.get("/settings/audit").body, 2500))
		}
		if n := len(w.hookBodies()); n != 0 {
			t.Fatalf("no channel yet, nothing should be sent: %d", n)
		}
	})

	ok("customise the overview: move, resize, add, remove, reload", func(t *testing.T) {
		tileRe := regexp.MustCompile(`data-i="(w\d+)" data-x="(\d+)" data-y="(\d+)" data-w="(\d+)" data-h="(\d+)"`)
		places := func() map[string][4]int {
			out := map[string][4]int{}
			for _, m := range tileRe.FindAllStringSubmatch(a.get("/?edit=1").body, -1) {
				var q [4]int
				for i := range q {
					q[i], _ = strconv.Atoi(m[i+2])
				}
				out[m[1]] = q
			}
			return out
		}
		before := places()
		if len(before) < 2 {
			t.Fatalf("edit mode shows %d tiles", len(before))
		}
		keys := make([]string, 0, len(before))
		for k := range before {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		tok := a.csrf("/?edit=1")
		// board.js sends this: every tile's place as JSON, with one moved to the bottom and one resized
		want := map[string][4]int{}
		for k, v := range before {
			want[k] = v
		}
		want[keys[0]] = [4]int{0, 150, 14, 7}
		want[keys[1]] = [4]int{25, 120, 11, 9}
		lay := map[string]map[string]int{}
		for k, v := range want {
			lay[k] = map[string]int{"X": v[0], "Y": v[1], "W": v[2], "H": v[3]}
		}
		raw, _ := json.Marshal(lay)
		if p := a.post("/board/layout", url.Values{"csrf": {tok}, "layout": {string(raw)}}); p.code != 303 {
			t.Fatalf("save layout: %d", p.code)
		}
		got := places()
		for _, k := range keys[:2] {
			if got[k] != want[k] {
				t.Errorf("after reload %s is %v, want %v", k, got[k], want[k])
			}
		}
		// a note widget is added, with a move that was not saved yet riding along, then removed again
		pending := map[string]map[string]int{}
		for k, v := range lay {
			pending[k] = v
		}
		pending[keys[0]] = map[string]int{"X": 1, "Y": 160, "W": 14, "H": 7}
		raw, _ = json.Marshal(pending)
		a.post("/board/add", url.Values{"csrf": {tok}, "type": {"note"}, "layout": {string(raw)}})
		got = places()
		if got[keys[0]] != [4]int{1, 160, 14, 7} {
			t.Errorf("the unsaved move was lost when a widget was added: %v", got[keys[0]])
		}
		if len(got) != len(before)+1 {
			t.Fatalf("add: %d tiles, want %d", len(got), len(before)+1)
		}
		for k := range got {
			if _, old := before[k]; !old {
				a.post("/board/widget/"+strings.TrimPrefix(k, "w")+"/remove", url.Values{"csrf": {tok}})
			}
		}
		if got = places(); len(got) != len(before) || got[keys[1]] != want[keys[1]] {
			t.Errorf("after remove: %d tiles (want %d), %s at %v", len(got), len(before), keys[1], got[keys[1]])
		}
		// put the board back the way it was found
		a.post("/board/layout", url.Values{"csrf": {tok}, "reset": {"1"}})
	})

	var chanTok string
	ok("alert channel: add, test message arrives", func(t *testing.T) {
		chanTok = a.csrf("/settings/alerts")
		hookURL := "generic+http://" + strings.TrimPrefix(w.hook.URL, "http://") + "/hook?template=json"
		p := a.post("/alerts", url.Values{"csrf": {chanTok}, "action": {"add"}, "name": {"Webhook"}, "url": {hookURL}})
		if p.code != 200 || !strings.Contains(p.body, "test message was sent") {
			t.Fatalf("add channel: %d %s", p.code, banner(p.body))
		}
		if len(w.hookBodies()) != 1 || !strings.Contains(w.hookBodies()[0], "this channel works") {
			t.Fatalf("test message not received: %q", w.hookBodies())
		}
		if strings.Contains(a.get("/settings/alerts").body, "127.0.0.1") {
			t.Fatal("a stored channel URL was shown again")
		}
	})

	ok("a ticked event reaches the channel by itself", func(t *testing.T) {
		boxes := url.Values{"csrf": {chanTok}, "action": {"events"}, "on_updates": {"1"}, "on_checkfail": {"1"}, "on_autofail": {"1"}, "on_runfail": {"1"}}
		for _, on := range []bool{true, false} { // switching the box off is still told
			before := len(w.hookBodies())
			if boxes.Del("on_security"); on {
				boxes.Set("on_security", "1")
			}
			if p := a.post("/alerts", boxes); p.code != 303 {
				t.Fatalf("save the boxes: %d", p.code)
			}
			for end := time.Now().Add(15 * time.Second); len(w.hookBodies()) == before && time.Now().Before(end); {
				time.Sleep(100 * time.Millisecond)
			}
			if got := w.hookBodies()[before:]; len(got) != 1 || !strings.Contains(got[0], "Changed what alerts are sent") {
				t.Fatalf("want one message, got %q", got)
			}
		}
	})

	ok("only NEW updates alert, and only once", func(t *testing.T) {
		before := len(w.hookBodies())
		w.pvePkgs.Store([]string{"libc6|2.41-1|2.41-2", "proxmox-kernel-6.14|6.14.8-1|6.14.11-2", "openssl|3.5.0-1|3.5.1-1"})
		w.haUpdates.Store([][3]string{{"HA Core", "2026.11.3", "2026.12.0"}, {"Zigbee2MQTT", "2.1.0", "2.2.0"}})
		a.scan()
		got := w.hookBodies()
		if len(got) != before+1 {
			t.Fatalf("want exactly one digest, got %d new messages: %q", len(got)-before, got[before:])
		}
		d := got[len(got)-1]
		if !strings.Contains(d, "openssl") || !strings.Contains(d, "Zigbee2MQTT") {
			t.Errorf("digest missing the new items: %s", d)
		}
		if strings.Contains(d, "libc6") || strings.Contains(d, "HA Core") || strings.Contains(d, "tailscale") {
			t.Errorf("digest repeats items that were already known: %s", d)
		}
		a.scan()
		if len(w.hookBodies()) != before+1 {
			t.Fatalf("the same update alerted twice")
		}
	})

	ok("a failing check alerts once, not every night", func(t *testing.T) {
		before := len(w.hookBodies())
		w.pveFail.Store(true)
		a.scan()
		if len(w.hookBodies()) != before+1 || !strings.Contains(w.hookBodies()[before], "check failed") {
			t.Fatalf("failure not alerted: %q", w.hookBodies()[before:])
		}
		a.scan()
		if len(w.hookBodies()) != before+1 {
			t.Fatal("a continuing failure alerted again")
		}
		if !strings.Contains(a.get("/").body, "Sys.Audit") {
			t.Error("the failure should explain the missing permission")
		}
		w.pveFail.Store(false)
		a.scan()
	})

	ok("an alert that could not be delivered is retried, not lost", func(t *testing.T) {
		before := len(w.hookBodies())
		w.pvePkgs.Store([]string{"libc6|2.41-1|2.41-2", "proxmox-kernel-6.14|6.14.8-1|6.14.11-2", "openssl|3.5.0-1|3.5.1-1", "curl|8.0-1|8.1-1"})
		w.hookFail.Store(1)
		a.scan() // webhook answers 502: delivery fails
		if len(w.hookBodies()) != before {
			t.Fatal("delivery should have failed")
		}
		a.scan() // webhook is back
		var found bool
		for _, b := range w.hookBodies()[before:] {
			if strings.Contains(b, "curl") {
				found = true
			}
		}
		if !found {
			t.Fatal("the update was never alerted after the first delivery failed")
		}
	})

	ok("credentials: test, bad rotation refused, good rotation works", func(t *testing.T) {
		p := a.get("/systems/credentials")
		for _, want := range []string{"Proxmox", "TrueNAS", "Home Assistant", "Docker VM OS", "Not needed", "Last changed"} {
			if !strings.Contains(p.body, want) {
				t.Errorf("credentials page missing %q", want)
			}
		}
		for _, s := range []string{pveSecret, tnKey, haToken} {
			if strings.Contains(p.body, s) {
				t.Fatal("a stored secret was displayed")
			}
		}
		tok := a.csrf("/systems/credentials")
		id := idOf(a, "Home Assistant")
		if r := a.post("/credentials/"+id+"/test", url.Values{"csrf": {tok}}); !strings.Contains(r.body, "Works.") {
			t.Fatalf("test now: %s", banner(r.body))
		}
		bad := a.post("/credentials/"+id+"/rotate", url.Values{"csrf": {tok}, "secret": {"a-token-that-ha-will-not-accept-xyz"}})
		if bad.code != 400 || !strings.Contains(bad.body, "nothing was changed") {
			t.Fatalf("bad rotation: %d", bad.code)
		}
		if r := a.post("/credentials/"+id+"/test", url.Values{"csrf": {tok}}); !strings.Contains(r.body, "Works.") {
			t.Fatal("the old credential must still work after a refused rotation")
		}
		w.haToken = "new-ha-token-dddddddddddddddddddd"
		if r := a.post("/credentials/"+id+"/rotate", url.Values{"csrf": {tok}, "secret": {w.haToken}}); r.code != 303 {
			t.Fatalf("good rotation: %d %s", r.code, banner(r.body))
		}
		if r := a.post("/credentials/"+id+"/test", url.Values{"csrf": {tok}}); !strings.Contains(r.body, "Works.") {
			t.Fatal("new credential not in use")
		}
	})

	var armedCmd string
	ok("patching: off by default, preview shows the script, arm hands off, credential is wiped", func(t *testing.T) {
		id := idOf(a, "Docker") // a Docker system has no machine address of its own: the dialog asks for it
		tok := a.csrf("/")
		// the old /patch pages are gone: they send you to the one update dialog
		if p := a.get("/patch/" + id); p.code != 303 || !strings.HasPrefix(p.loc, "/updates/start") {
			t.Fatalf("legacy patch page: %d %q", p.code, p.loc)
		}
		start := a.get("/updates/start?sel=" + id)
		if start.code != 303 || !strings.HasPrefix(start.loc, "/updates/") {
			t.Fatalf("dialog: %d %s", start.code, banner(start.body))
		}
		dlg := start.loc
		form := func(extra url.Values) url.Values {
			v := url.Values{"csrf": {tok}, "incs": {"1"}, "addr_" + id: {w.admin.Addr}, "ssh_user_" + id: {"root"}, "ssh_key_" + id: {w.admin.ClientPEM}, "when": {"at"},
				"at": {time.Now().Add(2 * time.Hour).Format("2006-01-02T15:04")}}
			for _, j := range regexp.MustCompile(`name="inc_(\d+)"`).FindAllStringSubmatch(a.get(dlg).body, -1) {
				v.Set("inc_"+j[1], "1")
			}
			for k, x := range extra {
				v[k] = x
			}
			return v
		}
		// the first press reads the machine's host key and shows its fingerprint: nothing is armed
		scan := a.post(dlg+"/run", form(url.Values{"when": {"now"}}))
		if scan.code == 303 || !strings.Contains(scan.body, "SHA256:") {
			t.Fatalf("host key must be shown for approval: %d %s", scan.code, banner(scan.body))
		}
		fp := regexp.MustCompile(`name="trust_` + id + `" value="([^"]+)"`).FindStringSubmatch(scan.body)
		if fp == nil {
			t.Fatalf("no fingerprint to approve: %s", banner(scan.body))
		}
		trust := url.Values{"trust_" + id: {html.UnescapeString(fp[1])}}
		// with its switch on, arming for a time needs the password and a fresh authenticator code
		if p := a.post("/settings", url.Values{"csrf": {tok}, "action": {"codes"}, "ask_signin": {"1"}, "ask_power": {"1"}, "ask_arm": {"1"}}); p.code != 303 {
			t.Fatalf("turning a switch on: %d", p.code)
		}
		if p := a.post(dlg+"/run", form(trust)); p.code != 401 {
			t.Fatalf("arming without a password and code: %d", p.code)
		}
		// a plain Update now needs only the signed-in session, and hands the update to the machine
		trust.Set("when", "now")
		if p := a.post(dlg+"/run", form(trust)); p.code != 303 {
			t.Fatalf("update now: %d %s", p.code, banner(p.body))
		}
		jobID := ""
		t.Cleanup(func() {
			if jobID == "" {
				t.Logf("commands: %q\njob: %s", w.admin.Commands(), strings.Join(strings.Fields(regexp.MustCompile(`<[^>]+>`).ReplaceAllString(a.get(dlg).body, " ")), " "))
			}
		})
		a.waitFor("hand-off", 20*time.Second, func() bool {
			for _, c := range w.admin.Commands() {
				if m := regexp.MustCompile(`systemd-run --quiet --unit=updmon-([A-Za-z0-9-]+)`).FindStringSubmatch(c); m != nil {
					jobID = m[1]
				}
			}
			return jobID != ""
		})
		for _, c := range w.admin.Commands() {
			if strings.Contains(c, "systemd-run --quiet --unit=updmon-"+jobID) {
				armedCmd = c
			}
		}
		if armedCmd == "" {
			t.Fatalf("arm command not seen: %q", w.admin.Commands())
		}
		m := regexp.MustCompile(`echo ([A-Za-z0-9+/=]+) \| base64 -d`).FindStringSubmatch(armedCmd)
		script, _ := base64.StdEncoding.DecodeString(m[1])
		if !strings.Contains(string(script), "apt-get update") || strings.Contains(string(script), "BEGIN") || strings.Contains(strings.ToLower(string(script)), "password") {
			t.Fatalf("script on the machine is wrong or carries a credential:\n%s", script)
		}
		if !strings.Contains(a.get("/automation?view=jobs&f=running").body, `">Log</a>`) {
			t.Fatal("handed-off job not listed")
		}
	})

	ok("another scan in flight is refused cleanly", func(t *testing.T) {
		tok := a.csrf("/")
		a.post("/scan", url.Values{"csrf": {tok}})
		p := a.post("/scan", url.Values{"csrf": {tok}})
		if p.code != 303 {
			t.Fatalf("double scan: %d", p.code)
		}
		a.waitFor("scan to finish", 30*time.Second, func() bool { return !strings.Contains(a.get("/").body, "Checking…</button>") })
	})

	ok("history and audit record what happened", func(t *testing.T) {
		if p := a.get("/"); p.code != 200 || !strings.Contains(p.body, "waiting") {
			t.Fatalf("history: %d", p.code)
		}
		m := regexp.MustCompile(`data-part="(/settings/audit\?f=all&amp;from=[^"]+)"><summary><b>Today`).FindStringSubmatch(a.get("/settings/audit").body)
		if m == nil {
			t.Fatal("the audit page has no Today")
		}
		p := a.get(strings.ReplaceAll(m[1], "&amp;", "&"))
		for _, want := range []string{"Set up Lighthouse", "Signed in", "Added a system", " systems in ", "Replaced a check login", "Confirmed an update"} {
			if !strings.Contains(p.body, want) {
				t.Errorf("audit missing %q", want)
			}
		}
	})

	ok("graceful stop; restart keeps data; backup code signs in; credentials still decrypt", func(t *testing.T) {
		a.stop()
		a.start()
		login2 := func() {
			a.post("/login", url.Values{"username": {"admin"}, "password": {adminPW}})
			tok := a.csrf("/login/second")
			if p := a.post("/login/second", url.Values{"csrf": {tok}, "code": {backupCodes[0]}}); p.loc != "/" {
				t.Fatalf("backup code sign-in after restart: %d %q", p.code, p.loc)
			}
		}
		if p := a.get("/"); p.loc != "/login" {
			// sessions may legitimately survive a restart; either way, sign in fresh
			tok := a.csrf("/")
			a.post("/logout", url.Values{"csrf": {tok}})
		}
		login2()
		if p := a.get("/systems"); !strings.Contains(p.body, "Proxmox") || !strings.Contains(p.body, "Docker VM OS") {
			t.Fatal("systems lost across a restart")
		}
		tok := a.csrf("/systems/credentials")
		if r := a.post("/credentials/"+idOf(a, "Proxmox")+"/test", url.Values{"csrf": {tok}}); !strings.Contains(r.body, "Works.") {
			t.Fatalf("stored credential unreadable after restart: %s", banner(r.body))
		}
		// the backup code was single-use
		a.post("/logout", url.Values{"csrf": {tok}})
		a.post("/login", url.Values{"username": {"admin"}, "password": {adminPW}})
		tok2 := a.csrf("/login/second")
		if p := a.post("/login/second", url.Values{"csrf": {tok2}, "code": {backupCodes[0]}}); p.code == 303 {
			t.Fatal("a backup code worked twice")
		}
		if p := a.post("/login/second", url.Values{"csrf": {tok2}, "code": {backupCodes[1]}}); p.loc != "/" {
			t.Fatalf("second backup code: %d", p.code)
		}
	})

	secretsToHide := func() map[string]string {
		return map[string]string{"proxmox secret": pveSecret, "truenas key": tnKey, "home assistant token": haToken, "rotated ha token": w.haToken,
			"admin password": adminPW, "monitor ssh key": firstLine(w.lin.ClientPEM, 2), "admin ssh key": firstLine(w.admin.ClientPEM, 2), "webhook url": w.hook.URL[len("http://"):],
			"totp secret (hex)": fmt.Sprintf("%x", totpSecret), "totp secret": base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(totpSecret), "a backup code": backupCodes[0]}
	}
	ok("no page shows a password, token or code", func(t *testing.T) {
		seen, todo, n := map[string]bool{}, []string{"/", "/systems", "/systems/credentials", "/automation", "/settings", "/settings/audit", "/api/summary"}, 0
		link := regexp.MustCompile(`(?:href|data-src|data-href)="(/[^"#]*)`)
		for len(todo) > 0 && n < 400 {
			p := html.UnescapeString(todo[0])
			todo = todo[1:]
			if seen[p] || strings.HasPrefix(p, "/static/") || strings.HasPrefix(p, "/go") {
				continue
			}
			seen[p] = true
			n++
			body := a.get(p).body
			for what, s := range secretsToHide() {
				if s != "" && strings.Contains(html.UnescapeString(body), s) {
					t.Errorf("%s is on %s", what, p)
				}
			}
			for _, m := range link.FindAllStringSubmatch(body, -1) {
				todo = append(todo, m[1])
			}
		}
		if n < 30 {
			t.Errorf("only %d pages were read", n)
		}
		t.Logf("read %d pages", n)
	})

	ok("a downloaded backup is restored, and Lighthouse starts again by itself", func(t *testing.T) {
		tok := a.csrf("/settings/backup")
		b := a.post("/settings", url.Values{"csrf": {tok}, "action": {"download"}, "lh_password": {adminPW}, "lh_code": {backupCodes[6]}})
		if !strings.HasPrefix(b.body, "SQLite format 3") {
			t.Fatalf("download: %d %s", b.code, banner(b.body))
		}
		a.post("/settings", url.Values{"csrf": {tok}, "action": {"general"}, "group": {"url"}, "external_url": {"https://after.example.net"}})
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		mw.WriteField("csrf", tok)
		mw.WriteField("lh_password", adminPW)
		mw.WriteField("lh_code", backupCodes[3])
		fw, _ := mw.CreateFormFile("backup", "b.db")
		io.WriteString(fw, b.body)
		mw.Close()
		req, _ := http.NewRequest("POST", a.base+"/settings/restore", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		if p := a.do(req); p.code != 200 || !strings.Contains(p.body, "Restoring") {
			t.Fatalf("restore: %d %s", p.code, banner(p.body))
		}
		a.waitFor("the restored start", 15*time.Second, func() bool {
			if !strings.Contains(a.log.String(), "restored a backup") {
				return false
			}
			resp, err := a.c.Get(a.base + "/healthz")
			if err != nil {
				return false
			}
			resp.Body.Close()
			return resp.StatusCode == 200
		})
		if p := a.get("/"); p.loc != "/login" {
			t.Fatalf("everyone signs in again after a restore: %d %q", p.code, p.loc)
		}
		a.post("/login", url.Values{"username": {"admin"}, "password": {adminPW}})
		tok = a.csrf("/login/second")
		if p := a.post("/login/second", url.Values{"csrf": {tok}, "code": {backupCodes[3]}}); p.loc == "/" {
			t.Fatal("the backup code that confirmed the restore worked again")
		}
		if p := a.post("/login/second", url.Values{"csrf": {tok}, "code": {backupCodes[4]}}); p.loc != "/" {
			t.Fatalf("sign-in after the restore: %d", p.code)
		}
		if p := a.get("/settings?s=address"); strings.Contains(p.body, "after.example.net") {
			t.Error("a change made after the backup is still there")
		}
		if m, _ := filepath.Glob(filepath.Join(a.dataDir, "backups", "before-restore-*.db")); len(m) != 1 {
			t.Errorf("the settings from before must be kept: %v", m)
		}
	})

	ok("lost master key degrades gracefully", func(t *testing.T) {
		a.stop()
		a.start("UPDMON_MASTER_KEY_FILE=" + filepath.Join(a.dataDir, "other.key"))
		a.post("/login", url.Values{"username": {"admin"}, "password": {adminPW}})
		tok := a.csrf("/login/second")
		// the authenticator secret is sealed with the lost key, so an authenticator code cannot be checked
		if p := a.post("/login/second", url.Values{"csrf": {tok}, "code": {auth.TOTP(totpSecret, time.Now().Unix(), 6)}}); p.loc == "/" {
			t.Fatal("an authenticator code was accepted although its secret cannot be decrypted")
		}
		// a backup code is only a hash, so it still works: the recovery route when the key is lost
		if p := a.post("/login/second", url.Values{"csrf": {tok}, "code": {backupCodes[2]}}); p.loc != "/" {
			t.Fatalf("backup code should still sign in: %d %q", p.code, p.loc)
		}
		// stored credentials cannot be read: the page says so instead of crashing
		ctok := a.csrf("/systems/credentials")
		if r := a.post("/credentials/"+idOf(a, "Proxmox")+"/test", url.Values{"csrf": {ctok}}); !strings.Contains(r.body, "cannot be read") {
			t.Fatalf("expected a clear message: %s", banner(r.body))
		}
		a.scan() // scanning with unreadable credentials records failures, it must not panic or hang
		if p := a.get("/"); !strings.Contains(p.body, "check failed") {
			t.Error("systems with unreadable credentials should show as failed")
		}
		a.stop()
		a.start() // original key again: everything works
		a.post("/login", url.Values{"username": {"admin"}, "password": {adminPW}})
		tok = a.csrf("/login/second")
		if p := a.post("/login/second", url.Values{"csrf": {tok}, "code": {backupCodes[5]}}); p.loc != "/" {
			t.Fatalf("original key should restore everything: %d %q", p.code, p.loc)
		}
		ctok = a.csrf("/systems/credentials")
		if r := a.post("/credentials/"+idOf(a, "Proxmox")+"/test", url.Values{"csrf": {ctok}}); !strings.Contains(r.body, "Works.") {
			t.Fatalf("credentials should decrypt again: %s", banner(r.body))
		}
	})

	ok("resource use and secret hygiene", func(t *testing.T) {
		if rss := a.rssKB(); rss > 100*1024 {
			t.Errorf("peak RSS %d MB exceeds the 100 MB goal", rss/1024)
		} else {
			t.Logf("peak RSS: %d MB", rss/1024)
		}
		a.stop()
		secretsToHide := secretsToHide()
		entries, _ := os.ReadDir(a.dataDir)
		if len(entries) == 0 {
			t.Error("the data folder is empty")
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if e.Name() == "master.key" || e.Name() == "other.key" || e.Name() == "tls.key" || e.Name() == "tls.crt" {
				continue
			}
			b, _ := os.ReadFile(filepath.Join(a.dataDir, e.Name()))
			for what, s := range secretsToHide {
				if s != "" && bytes.Contains(b, []byte(s)) {
					t.Errorf("%s found in plaintext in %s", what, e.Name())
				}
			}
		}
		copies, _ := filepath.Glob(filepath.Join(a.dataDir, "backups", "*"))
		for _, f := range copies {
			b, _ := os.ReadFile(f)
			for what, s := range secretsToHide {
				if s != "" && bytes.Contains(b, []byte(s)) {
					t.Errorf("%s found in plaintext in %s", what, filepath.Base(f))
				}
			}
		}
		all := strings.Join(a.allLogs, "\n")
		for what, s := range secretsToHide {
			if s != "" && strings.Contains(all, s) {
				t.Errorf("%s found in the process log", what)
			}
		}
		if strings.Contains(all, "panic") || strings.Contains(all, "goroutine ") {
			t.Errorf("a panic appears in the log:\n%s", all)
		}
		for _, f := range []string{"master.key", "tls.key"} {
			fi, err := os.Stat(filepath.Join(a.dataDir, f))
			if err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("%s must exist with mode 0600: %v %v", f, err, fi)
			}
		}
	})
	_ = context.Background
}

func idOf(a *app, name string) string {
	a.t.Helper()
	p := a.get("/systems")
	body := strings.ReplaceAll(p.body, "\n", "")
	// the row's name is followed, inside the same row, by its Edit link
	m := regexp.MustCompile(`<b class="nmt">` + regexp.QuoteMeta(name) + `</b>.*?href="/systems/(\d+)"`).FindStringSubmatch(body)
	if m == nil {
		a.t.Fatalf("no system named %q", name)
	}
	return m[1]
}

func banner(body string) string {
	for _, k := range []string{`role="alert"`, `role="status"`} {
		if i := strings.Index(body, k); i >= 0 {
			if j := strings.Index(body[i:], "</p>"); j > 0 {
				return body[i : i+j]
			}
		}
	}
	return "(no banner)"
}

// firstLine returns the n-th line of a PEM (a slice of the key body that must never be stored in plaintext).
func firstLine(pem string, n int) string {
	l := strings.Split(pem, "\n")
	if n < len(l) {
		return l[n]
	}
	return ""
}

// plainText is a page without its tags, cut to n bytes, for failure messages.
func plainText(body string, n int) string {
	t := regexp.MustCompile(`(?s)<(script|style)[^>]*>.*?</(script|style)>|<[^>]+>`).ReplaceAllString(body, " ")
	t = strings.Join(strings.Fields(html.UnescapeString(t)), " ")
	return t[:min(len(t), n)]
}

func tail(s string, n int) string { return s[max(0, len(s)-n):] }
