package notify

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDigest(t *testing.T) {
	if title, _ := Digest(nil, false); title != "" {
		t.Fatal("nothing to say, say nothing")
	}
	title, body := Digest([]Item{
		{System: "homelab", Kind: "proxmox", Lines: []string{"libc6 1 -> 2", "pve-manager 9.3.0 -> 9.3.1"}},
		{System: "truenas", Kind: "truenas", Failed: "ENONET no network"},
	}, false)
	if title != "Lighthouse: 2 new updates, 1 checks failed" || !strings.Contains(body, "! truenas (truenas): check failed") || !strings.Contains(body, "- libc6 1 -> 2") {
		t.Fatalf("%q\n%s", title, body)
	}
	long := make([]string, 20)
	for i := range long {
		long[i] = strings.Repeat("x", 100)
	}
	_, body = Digest([]Item{{System: "s", Kind: "k", Lines: long}}, true)
	if !strings.Contains(body, "...and 14 more") || len(body) > 1600 {
		t.Fatal(len(body))
	}
	if title, _ = Digest([]Item{{System: "s", Kind: "k", Lines: []string{"a"}}}, true); title != "Lighthouse weekly: 1 updates waiting" {
		t.Fatal(title)
	}
}

func TestSendGenericWebhookAndRedaction(t *testing.T) {
	var got string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		w.WriteHeader(200)
	}))
	defer s.Close()
	url := "generic+" + s.URL + "/api/webhook/SECRETID?template=json"
	if err := Send(context.Background(), url, "T", "hello"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "hello") || !strings.Contains(got, "\"title\":\"T\"") {
		t.Fatalf("body %q", got)
	}
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer fail.Close()
	err := Send(context.Background(), "generic+"+fail.URL+"/api/webhook/SECRETID", "T", "x")
	if err == nil || strings.Contains(err.Error(), "SECRETID") {
		t.Fatal("errors must not leak the webhook id:", err)
	}
}

func TestUnsupportedAndSecretSafe(t *testing.T) {
	err := Validate("mqtt://user:hunter2-secret@broker.example/topic")
	if err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("mqtt must not be offered: %v", err)
	}
	if strings.Contains(err.Error(), "hunter2-secret") {
		t.Fatal("the URL's secret leaked into an error")
	}
	for _, u := range []string{"ntfy://ntfy.sh/some-topic", "generic+https://example.org/hook?template=json", "discord://token@12345"} {
		if err := Validate(u); err != nil {
			t.Errorf("%s should be accepted: %v", Scheme(u), err)
		}
	}
	if err := Validate("://bad url \x7f"); err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestDigestCarriesTheDeepLinks(t *testing.T) {
	_, body := Digest([]Item{
		{ID: 1, System: "Docker", Kind: "docker", Lines: []string{"web: newer image"}, Link: "https://lh.example/updates/start?sel=1%3Ac%3Aweb"},
		{ID: 2, System: "NAS", Kind: "truenas", Failed: "refused", Link: "https://lh.example/systems"},
		{ID: 3, System: "Plain", Kind: "linux", Lines: []string{"libc6"}},
	}, false)
	for _, want := range []string{"Update: https://lh.example/updates/start?sel=1%3Ac%3Aweb", "Open: https://lh.example/systems"} {
		if !strings.Contains(body, want) {
			t.Errorf("digest lacks %q:\n%s", want, body)
		}
	}
	if strings.Count(body, "http") != 2 {
		t.Errorf("a system without a link must not get one:\n%s", body)
	}
}
