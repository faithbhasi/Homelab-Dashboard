package web

import (
	"bytes"
	"encoding/base64"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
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
	if !strings.Contains(apps, `enctype="multipart/form-data"`) || !strings.Contains(apps, "/static/logoctl.js") || !strings.Contains(apps, `data-logoctl`) || !strings.Contains(apps, `data-lzone`) {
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
	h.st.SetSetting("apps", `[{"id":1,"name":"Firefox","url":"http://x","logo":`+strconv.FormatInt(id, 10)+`},{"id":2,"name":"Plex","url":"http://y"}]`)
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
