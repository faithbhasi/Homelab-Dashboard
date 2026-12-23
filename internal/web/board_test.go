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
	items := []boardItem{{Key: "a1"}, {Key: "a2"}, {Key: "w1", Widget: widgetView{Widget: Widget{Type: "containers"}}}, {Key: "a3"}}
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
	items = []boardItem{{Key: "a1"}}
	layoutBoard(items, map[string]Place{"a1": {0, 0, 9, 1}}, 4)
	if items[0].P.W != 3 {
		t.Fatalf("oversize place kept: %+v", items[0].P)
	}
}

func TestBoardSettingsAndImages(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	good := map[string]map[string]string{
		"name":       {"title": "Homelab", "tab": "dash"},
		"advanced":   {"cols": "10", "mcols": "2", "status_off": "1"},
		"colours":    {"acc_l": "custom", "acc_l_hex": "#ff8800", "acc_d": "blue", "devaccent": "green", "secondary": "#112233"},
		"layout":     {"density": "cozy", "size": "normal", "font": "system", "corners": "round", "radius": "20", "card": "outlined", "tile": "m", "nav": "full"},
		"background": {"bg_mode": "picture", "blur": "0", "dim": "0", "opacity": "80", "bg_attach": "fixed", "bg_size": "cover", "bg_repeat": "no-repeat"},
	}
	files := map[string]map[string][]byte{"name": {"logo": pngBytes(t, 20, 20)}, "background": {"bg": pngBytes(t, 64, 64)}}
	for sub, v := range good {
		if code := h.look(tok, sub, v, files[sub]); code != 303 {
			t.Fatalf("save %s: %d", sub, code)
		}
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
	if code := h.look(tok, "name", good["name"], map[string][]byte{"logo": svg}); code != 400 {
		t.Errorf("svg accepted: %d", code)
	}
	if code := h.look(tok, "name", good["name"], map[string][]byte{"favicon": []byte("GIF89a not a gif")}); code != 400 {
		t.Errorf("bad gif accepted: %d", code)
	}
	change := func(sub, k, v string) int {
		f := map[string]string{}
		for a, b := range good[sub] {
			f[a] = b
		}
		f[k] = v
		return h.look(tok, sub, f, nil)
	}
	for _, x := range [][3]string{{"colours", "acc_l_hex", "red"}, {"advanced", "cols", "99"}, {"background", "opacity", "5"}, {"layout", "radius", "-3"}} {
		if code := change(x[0], x[1], x[2]); code != 400 {
			t.Errorf("%s=%s accepted: %d", x[1], x[2], code)
		}
	}
	if code, _ := h.multipart("/settings/appearance", map[string]string{"s": "name", "title": "x"}, nil); code != 403 {
		t.Errorf("no csrf: %d", code)
	}
	// removing an image, and the defaults
	change("name", "remove_logo", "1")
	change("colours", "acc_l", "blue")
	change("layout", "radius", "")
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
	h.st.SetSetting("board_v", "3")
	h.st.SetSetting("widgets", `[{"id":1,"type":"apps"},{"id":2,"type":"clock"}]`)
	h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Dead"}, "url_new": {"http://127.0.0.1:1"}, "check_new": {"1"}})
	h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Two"}, "url_new": {"http://127.0.0.1:2"}})
	h.post("/widgets", url.Values{"csrf": {tok}, "act": {"save"}, "type_new": {"note"}, "text_new": {"hi"}})
	if _, body, _ := h.get("/"); !strings.Contains(body, `<i class="dot bad"></i><b>Dead`) {
		t.Fatalf("status dot missing before the switch")
	}
	h.look(tok, "advanced", map[string]string{"cols": "6", "mcols": "3", "status_off": "1"}, nil)
	if _, body, _ := h.get("/"); strings.Contains(body, `<i class="dot`) {
		t.Errorf("status dot shown although checks are off")
	}
	// drag-and-drop save: JSON from the editor
	lay, _ := json.Marshal(map[string]Place{"w1": {X: 4, Y: 2, W: 2, H: 2}, "w2": {X: 4, Y: 2, W: 1, H: 1}})
	if code, _, _ := h.post("/board/layout", url.Values{"csrf": {tok}, "layout": {string(lay)}}); code != 303 && code != 200 {
		t.Fatalf("save layout: %d", code)
	}
	_, css, _ := h.get("/board.css")
	if !strings.Contains(css, `[data-i="w1"]{--rh:2;`) || !strings.Contains(css, "grid-column:5/span 2;grid-row:3/span 2") {
		t.Errorf("saved place missing: %s", css)
	}
	if strings.Count(css, "grid-column:5/span 1;grid-row:3/span 1") > 0 {
		t.Errorf("overlapping item was not moved: %s", css)
	}
	// outside the grid is refused
	bad, _ := json.Marshal(map[string]Place{"w1": {X: 5, Y: 0, W: 3, H: 1}})
	if code, _, _ := h.post("/board/layout", url.Values{"csrf": {tok}, "layout": {string(bad)}}); code != 400 {
		t.Errorf("off-grid place accepted: %d", code)
	}
	// the plain form works too, with columns counted from 1
	h.post("/board/layout", url.Values{"csrf": {tok}, "x_w1": {"1"}, "y_w1": {"1"}, "w_w1": {"3"}, "h_w1": {"3"},
		"x_w2": {"4"}, "y_w2": {"1"}, "w_w2": {"2"}, "h_w2": {"1"}, "x_w3": {"1"}, "y_w3": {"4"}, "w_w3": {"2"}, "h_w3": {"1"}})
	if _, css, _ = h.get("/board.css"); !strings.Contains(css, `[data-i="w1"]{--rh:3;grid-column:1/span 3;grid-row:1/span 3`) {
		t.Errorf("form place missing: %s", css)
	}
	if code, body, _ := h.get("/board/layout"); code != 200 || !strings.Contains(body, `name="x_w1"`) {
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
