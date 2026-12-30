package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

// a 1x1 PNG
var tinyPNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")

func (h *harness) upload(path, csrf, filename string, data []byte, json bool) (int, string, string) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("csrf", csrf)
	fw, _ := mw.CreateFormFile("file", filename)
	fw.Write(data)
	mw.Close()
	req, _ := http.NewRequest("POST", h.ts.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if json {
		req.Header.Set("X-Requested-With", "lh")
	}
	resp, err := h.c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var b bytes.Buffer
	b.ReadFrom(resp.Body)
	return resp.StatusCode, b.String(), resp.Header.Get("Location")
}

func TestLogoUploadPasteServeAndUseOnATile(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	tok := h.csrf("/apps")
	// a pasted image arrives as a file named pasted.png and comes back as JSON
	c, body, _ := h.upload("/logos", tok, "pasted.png", tinyPNG, true)
	if c != 200 || !strings.Contains(body, `"id":1`) {
		t.Fatalf("paste upload: %d %s", c, body)
	}
	// it is served with its own type, nosniff and a sandbox
	resp, err := h.c.Get(h.ts.URL + "/logos/1")
	if err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" || resp.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("serving: %v %+v", err, resp)
	}
	resp.Body.Close()
	// not an image, or an SVG, is refused
	if c, _, _ := h.upload("/logos", tok, "x.png", []byte("<svg onload=alert(1)>"), true); c != 400 {
		t.Fatalf("svg must be refused: %d", c)
	}
	if c, _, _ := h.upload("/logos", tok, "big.png", append(append([]byte{}, tinyPNG...), make([]byte, 600<<10)...), true); c != 400 && c != 413 {
		t.Fatalf("an image over 512 KB must be refused: %d", c)
	}
	// choosing it on an app puts it on the tile, and a built-in icon works too
	if c, _, _ := h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Plex"}, "url_new": {"http://10.0.0.5:32400"}, "logo_new": {"l:1"}}); c != 303 {
		t.Fatalf("save app: %d", c)
	}
	if c, _, _ := h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Pi"}, "url_new": {"http://10.0.0.6"}, "logo_new": {"i:server"}}); c != 303 {
		t.Fatalf("save app 2: %d", c)
	}
	_, page, _ := h.get("/")
	if !strings.Contains(page, `src="/logos/1"`) || !strings.Contains(page, "<svg viewBox") {
		t.Fatal("the tiles must show the uploaded logo and the built-in icon")
	}
	// removing the logo clears it from the app and the tile falls back to the letter
	if c, _, _ := h.post("/logos/1/delete", url.Values{"csrf": {tok}}); c != 303 {
		t.Fatalf("delete: %d", c)
	}
	_, page, _ = h.get("/")
	if strings.Contains(page, `src="/logos/1"`) {
		t.Fatal("the removed logo must be gone from the tile")
	}
	// the Apps page offers the upload form and the paste script
	_, apps, _ := h.get("/apps")
	if !strings.Contains(apps, `enctype="multipart/form-data"`) || !strings.Contains(apps, "/static/logoctl.js") || !strings.Contains(apps, `data-logoctl`) || !strings.Contains(apps, `class="logobox"`) {
		t.Fatal("the Apps page lacks the one Logo control")
	}
	if strings.Contains(apps, `id="pastezone"`) || strings.Contains(apps, `action="/logos"`) || strings.Contains(apps, ">Logos</h2>") {
		t.Fatal("the separate paste box, upload form and Logos section must be gone")
	}
}

func TestLogosNeedASession(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	tok := h.csrf("/apps")
	h.upload("/logos", tok, "a.png", tinyPNG, true)
	h2 := newHarness(t) // a different, signed-out client
	if c, _, _ := h2.get("/logos/1"); c == 200 {
		t.Fatal("a logo must not be served to a signed-out client")
	}
}

func TestInitialsFallback(t *testing.T) {
	for in, want := range map[string]string{"Plex": "PX", "Home Assistant": "HA", "Nextcloud AIO Server": "NS", "x": "X", "": "?", "  ": "?", "élan": "ÉN", "日本語": "日語", "Pi-hole": "PE", "my app": "MA"} {
		if got := initials(in); got != want {
			t.Errorf("initials(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSamePictureIsStoredOnce(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	a, _ := h.st.AddLogo("one", "image/png", tinyPNG)
	b, _ := h.st.AddLogo("two", "image/png", tinyPNG)
	if a != b {
		t.Fatalf("the same bytes got two ids: %d %d", a, b)
	}
	if ls, _ := h.st.Logos(); len(ls) != 1 {
		t.Fatalf("%d logos stored", len(ls))
	}
}

// A picture chosen in the Logo control travels with the Apps form (no JavaScript needed), and a file that is not a
// picture is refused with a reason.
func TestLogoFileInTheAppsForm(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	tok := h.csrf("/apps")
	post := func(file []byte) (int, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		mw.WriteField("csrf", tok)
		mw.WriteField("name_new", "Plex")
		mw.WriteField("url_new", "http://10.0.0.2:32400")
		fw, _ := mw.CreateFormFile("file_new", "plex.png")
		fw.Write(file)
		mw.Close()
		req, _ := http.NewRequest("POST", h.ts.URL+"/apps", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := h.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var b bytes.Buffer
		b.ReadFrom(resp.Body)
		return resp.StatusCode, b.String()
	}
	if c, body := post([]byte("not a picture")); c != 400 || !strings.Contains(body, "not a PNG, JPEG, GIF or WebP") {
		t.Fatalf("a non-picture must be refused with a reason: %d", c)
	}
	if len(h.srv.loadApps()) != 0 {
		t.Fatal("nothing may be saved when the picture is refused")
	}
	post(tinyPNG)
	apps := h.srv.loadApps()
	if len(apps) != 1 || apps[0].Logo == 0 {
		t.Fatalf("the picture was not chosen: %+v", apps)
	}
	_, page, _ := h.get("/")
	if !strings.Contains(page, `src="/logos/`) {
		t.Error("the tile must show the picture")
	}
}

func TestAPictureHasNoTintedSquareBehindIt(t *testing.T) {
	h := newHarness(t)
	h.login()
	id, _ := h.st.AddLogo("pic", "image/png", tinyPNG)
	h.srv.saveApps([]App{{ID: 1, Name: "Firefox", URL: "http://x", Logo: id}, {ID: 2, Name: "Plex", URL: "http://y"}})
	_, body, _ := h.get("/")
	if !strings.Contains(body, `class="glyph hue`) {
		t.Skip("apps are not drawn as glyph tiles here")
	}
	if !strings.Contains(body, ` pic" aria-hidden="true"><img class="glyphimg"`) {
		t.Error("a tile with a picture must carry the pic class")
	}
	if strings.Count(body, ` pic" aria-hidden`) != 1 {
		t.Error("a letter tile must keep its tint")
	}
	_, css, _ := h.get("/static/style.css")
	if !strings.Contains(css, ".lt.pic,.glyph.pic{background:none}") {
		t.Error("the stylesheet does not clear the tint of picture tiles")
	}
}

// A container and its host each take a logo in their details popup. Tiles show the logo of the system they belong to
// until they have their own.
func TestSystemsHaveLogosAndTilesFollowThem(t *testing.T) {
	h := newHarness(t)
	h.login()
	tid, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy:2375"})
	h.srv.Runner.Check = func(context.Context, string, map[string]string, []byte) checks.Result {
		return checks.Result{Checked: time.Now(), FoundAll: true, Resources: []checks.Resource{{Name: "web", Type: "container", Status: "running"}},
			Found: []checks.Found{{Kind: "container", Key: "web", Name: "web"}}}
	}
	h.scan()
	id := map[string]int64{}
	its, _ := h.st.Items(tid)
	for _, i := range its {
		id[i.Kind] = i.ID
	}
	// one tile was made for the container, one is linked to it by hand, one to the host
	h.srv.saveApps([]App{{ID: 1, Name: "Made", URL: "http://a", Item: id["container"], System: tid, Container: "web"}, {ID: 2, Name: "Linked", URL: "http://b", System: tid, Container: "web"}, {ID: 3, Name: "Machine", URL: "http://c", System: tid}})
	tok := h.csrf("/apps")
	pic := func(name string, b byte) string {
		l, err := h.st.AddLogo(name, "image/png", append(append([]byte{}, tinyPNG...), b))
		if err != nil {
			t.Fatal(err)
		}
		return itoa(l)
	}
	web, vm, own := pic("web", 1), pic("vm", 2), pic("own", 3)
	set := func(kind, logo string) int {
		c, _, _ := h.post("/items/"+itoa(id[kind])+"/logo", url.Values{"csrf": {tok}, "logo_item": {logo}})
		return c
	}
	if a, b := set("container", "l:"+web), set("host", "l:"+vm); a != 303 || b != 303 {
		t.Fatalf("saving the logos: %d %d", a, b)
	}
	shows := func(path, logo string, want int) {
		t.Helper()
		_, page, _ := h.get(path)
		if n := strings.Count(page, `src="/logos/`+logo+`"`); n != want {
			t.Errorf("%s shows logo %s %d times, want %d", path, logo, n, want)
		}
	}
	shows("/systems", web, 1)
	shows("/systems", vm, 1)
	shows("/", web, 3) // its row in the table and two tiles
	shows("/", vm, 2)
	shows("/apps", web, 2)
	shows("/systems/"+itoa(tid)+"/details", vm, 1)
	shows("/systems/"+itoa(tid)+"/details?sel="+url.QueryEscape(itoa(tid)+":c:web"), web, 1)
	if _, page, _ := h.get("/apps"); strings.Contains(page, `value="l:`+web) {
		t.Error("saving the apps page must not turn the logo of the system into one of the app")
	}

	// a check keeps it, a logo of the app itself wins, and removing either falls back
	h.scan()
	apps := h.srv.loadApps()
	apps[1].Logo, _ = strconv.ParseInt(own, 10, 64)
	h.srv.saveApps(apps)
	shows("/", own, 1)
	shows("/", web, 2)
	set("container", "")
	shows("/", web, 0)
	h.post("/logos/"+vm+"/delete", url.Values{"csrf": {tok}})
	shows("/", vm, 0)
	set("container", "l:9999") // there is no such picture
	shows("/systems", "9999", 0)
	if c, _, _ := h.post("/items/"+itoa(id["host"])+"/logo", url.Values{"csrf": {"wrong"}, "logo_item": {"l:" + web}}); c != 403 {
		t.Errorf("without the form token: %d", c)
	}
}

// A logo is no edit that keeps an app the owner made from being linked: that would give it a second tile.
func TestALogoDoesNotMakeASecondTile(t *testing.T) {
	h := newHarness(t)
	h.login()
	tid, _ := h.st.CreateTarget("VM", "docker", map[string]string{"url": "http://proxy:2375"})
	h.st.SyncItems(tid, []checks.Found{{Kind: "container", Key: "web", Name: "web"}}, true)
	its, _ := h.st.Items(tid)
	h.st.EditItem(its[0].ID, map[string]string{"logo": "1"})
	h.srv.saveApps([]App{{ID: 1, Name: "Mine", URL: "http://192.0.2.5", System: tid, Container: "web"}})
	h.st.SetItemURL(its[0].ID, "http://192.0.2.5:80")
	h.srv.makeTiles(tid, true)
	if a := h.srv.loadApps(); len(a) != 1 || a[0].Item != its[0].ID {
		t.Fatalf("%+v", a)
	}
}
