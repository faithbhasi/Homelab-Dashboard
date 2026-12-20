package web

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	im.Set(0, 0, color.RGBA{255, 0, 0, 255})
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func (h *harness) multipart(path string, fields map[string]string, files map[string][]byte) (int, string) {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	for k, v := range files {
		fw, _ := mw.CreateFormFile(k, k+".bin")
		fw.Write(v)
	}
	mw.Close()
	req, _ := http.NewRequest("POST", h.ts.URL+path, &b)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := h.c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	code, body, _ := h.read(resp)
	return code, body
}

func TestLayoutBoardAutoPlacesAndKeepsSaved(t *testing.T) {
	items := []boardItem{{Key: "a1", Kind: "app"}, {Key: "a2", Kind: "app"}, {Key: "w1", Kind: "widget", Widget: widgetView{Widget: Widget{Type: "containers"}}}, {Key: "a3", Kind: "app"}}
	layoutBoard(items, map[string]Place{"a2": {5, 0, 1, 1}, "a3": {5, 0, 1, 1}}, 6)
	if items[1].P != (Place{5, 0, 1, 1}) {
		t.Fatalf("saved place lost: %+v", items[1].P)
	}
	for i := range items {
		for j := i + 1; j < len(items); j++ {
			if items[i].P.hit(items[j].P) {
				t.Fatalf("%s and %s overlap: %+v %+v", items[i].Key, items[j].Key, items[i].P, items[j].P)
			}
		}
		if items[i].P.X+items[i].P.W > 6 {
			t.Fatalf("%s leaves the grid: %+v", items[i].Key, items[i].P)
		}
	}
	// a place wider than the grid is ignored
	items = []boardItem{{Key: "a1", Kind: "app"}}
	layoutBoard(items, map[string]Place{"a1": {0, 0, 9, 1}}, 4)
	if items[0].P.W != 1 {
		t.Fatalf("oversize place kept: %+v", items[0].P)
	}
}

func TestBoardSettingsAndImages(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	good := map[string]string{"csrf": tok, "title": "Homelab", "tab": "dash", "cols": "10", "mcols": "2", "primary": "#ff8800", "secondary": "#112233",
		"radius": "20", "opacity": "80", "bg_attach": "fixed", "bg_size": "cover", "bg_repeat": "no-repeat", "status_off": "1"}
	if code, _ := h.multipart("/board", good, map[string][]byte{"logo": pngBytes(t, 20, 20), "bg": pngBytes(t, 64, 64)}); code != 303 {
		t.Fatalf("save: %d", code)
	}
	if code, body, _ := h.get("/board.css"); code != 200 || !strings.Contains(body, "--acc-l:#ff8800") || !strings.Contains(body, "--r:20px") ||
		!strings.Contains(body, "var(--card) 80%") || !strings.Contains(body, "url(/board/img/bg?v=") || !strings.Contains(body, ".board{--cols:10}") {
		t.Fatalf("board.css wrong (%d): %s", code, body)
	}
	_, page, _ := h.get("/")
	for _, want := range []string{"<title>Overview · dash</title>", `href="/board.css"`, "/board/img/logo?v=png-", `class="logo"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	resp, err := h.c.Get(h.ts.URL + "/board/img/logo")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("logo: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	// refused: svg, text posing as an image, a wrong colour, too many columns
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if code, _ := h.multipart("/board", good, map[string][]byte{"logo": svg}); code != 400 {
		t.Errorf("svg accepted: %d", code)
	}
	if code, _ := h.multipart("/board", good, map[string][]byte{"favicon": []byte("GIF89a not a gif")}); code != 400 {
		t.Errorf("bad gif accepted: %d", code)
	}
	for k, v := range map[string]string{"primary": "red", "cols": "99", "opacity": "5", "radius": "-3"} {
		bad := map[string]string{}
		for a, b := range good {
			bad[a] = b
		}
		bad[k] = v
		if code, _ := h.multipart("/board", bad, nil); code != 400 {
			t.Errorf("%s=%s accepted: %d", k, v, code)
		}
	}
	if code, _ := h.multipart("/board", map[string]string{"title": "x"}, nil); code != 403 {
		t.Errorf("no csrf: %d", code)
	}
	// removing an image, and the theme accent default
	rm := map[string]string{}
	for a, b := range good {
		rm[a] = b
	}
	rm["remove_logo"], rm["primary_default"], rm["radius"] = "1", "1", ""
	h.multipart("/board", rm, nil)
	if code, _, _ := h.get("/board/img/logo"); code != 404 {
		t.Errorf("logo still served: %d", code)
	}
	if _, body, _ := h.get("/board.css"); strings.Contains(body, "ff8800") || strings.Contains(body, "--r:") {
		t.Errorf("defaults not restored: %s", body)
	}
}

func TestBoardLayoutAndStatusSwitch(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	// this test places single app tiles and one widget by hand, so start from a board with no default widgets
	h.st.SetSetting("board_v", "2")
	h.st.SetSetting("board_apptiles", "1")
	h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Dead"}, "url_new": {"http://127.0.0.1:1"}, "check_new": {"1"}})
	h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Two"}, "url_new": {"http://127.0.0.1:2"}})
	h.post("/widgets", url.Values{"csrf": {tok}, "act": {"save"}, "type_new": {"note"}, "text_new": {"hi"}})
	if _, body, _ := h.get("/"); !strings.Contains(body, `class="st down"`) {
		t.Fatalf("status dot missing before the switch")
	}
	h.multipart("/board", map[string]string{"csrf": tok, "title": "L", "cols": "6", "mcols": "3", "opacity": "100", "bg_attach": "fixed", "bg_size": "cover", "bg_repeat": "no-repeat", "status_off": "1"}, nil)
	if _, body, _ := h.get("/"); strings.Contains(body, `class="st `) {
		t.Errorf("status dot shown although checks are off")
	}
	// drag-and-drop save: JSON from the editor
	lay, _ := json.Marshal(map[string]Place{"a1": {X: 4, Y: 2, W: 2, H: 2}, "a2": {X: 4, Y: 2, W: 1, H: 1}})
	if code, _, _ := h.post("/board/layout", url.Values{"csrf": {tok}, "layout": {string(lay)}}); code != 303 && code != 200 {
		t.Fatalf("save layout: %d", code)
	}
	_, css, _ := h.get("/board.css")
	if !strings.Contains(css, `[data-i="a1"]{--h:`) || !strings.Contains(css, "grid-column:5/span 2;grid-row:3/span 2") {
		t.Errorf("saved place missing: %s", css)
	}
	if strings.Count(css, "grid-column:5/span 1;grid-row:3/span 1") > 0 {
		t.Errorf("overlapping item was not moved: %s", css)
	}
	// outside the grid is refused
	bad, _ := json.Marshal(map[string]Place{"a1": {X: 5, Y: 0, W: 3, H: 1}})
	if code, _, _ := h.post("/board/layout", url.Values{"csrf": {tok}, "layout": {string(bad)}}); code != 400 {
		t.Errorf("off-grid place accepted: %d", code)
	}
	// the plain form works too, with columns counted from 1
	h.post("/board/layout", url.Values{"csrf": {tok}, "x_a1": {"1"}, "y_a1": {"1"}, "w_a1": {"3"}, "h_a1": {"1"},
		"x_a2": {"4"}, "y_a2": {"1"}, "w_a2": {"1"}, "h_a2": {"1"}, "x_w1": {"5"}, "y_w1": {"1"}, "w_w1": {"2"}, "h_w1": {"1"}})
	if _, css, _ = h.get("/board.css"); !strings.Contains(css, `[data-i="a1"]{--h:`) || !strings.Contains(css, "grid-column:1/span 3;grid-row:1/span 1") {
		t.Errorf("form place missing: %s", css)
	}
	if code, body, _ := h.get("/board/layout"); code != 200 || !strings.Contains(body, `name="x_a1"`) {
		t.Errorf("layout form: %d", code)
	}
	// edit mode (grid style only) loads the layout script, normal mode does not; every script is first-party
	h.st.SetSetting("board_view", "grid")
	_, edit, _ := h.get("/?edit=1")
	_, plain, _ := h.get("/")
	for _, page := range []string{edit, plain} {
		if strings.Count(page, "<script") != strings.Count(page, `<script src="/static/`) {
			t.Errorf("a script that is not first-party:\n%.400s", page)
		}
	}
	if !strings.Contains(edit, `src="/static/board.js"`) || strings.Contains(plain, "board.js") || strings.Contains(edit, `http-equiv="refresh"`) {
		t.Errorf("edit mode page wrong")
	}
	resp, _ := h.c.Get(h.ts.URL + "/")
	resp.Body.Close()
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self';") || strings.Contains(csp, "unsafe") {
		t.Errorf("csp: %s", csp)
	}
	if code, _, _ := h.post("/board/layout", url.Values{"csrf": {tok}, "reset": {"1"}}); code != 303 && code != 200 {
		t.Errorf("reset: %d", code)
	}
}
