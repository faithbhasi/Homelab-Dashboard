package web

import (
	"bytes"
	"encoding/base64"
	"mime/multipart"
	"net/http"
	"net/url"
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
	if !strings.Contains(apps, `enctype="multipart/form-data"`) || !strings.Contains(apps, "/static/logopaste.js") || !strings.Contains(apps, `data-logorow`) || !strings.Contains(apps, `id="pastezone"`) {
		t.Fatal("the Apps page lacks the upload form, the paste script or the logo row")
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
