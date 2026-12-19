package hapush

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const secret = "a shared secret of 25+ chars!!"

type ha struct {
	srv  *httptest.Server
	last map[string]any
	raw  string
}

func newHA(t *testing.T, status int) *ha {
	h := &ha{}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b strings.Builder
		buf := make([]byte, 2048)
		n, _ := r.Body.Read(buf)
		b.Write(buf[:n])
		h.raw = b.String()
		json.Unmarshal(buf[:n], &h.last)
		w.WriteHeader(status)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func callback(t *testing.T, s *Service, sec, ch, num string) int {
	req := httptest.NewRequest("POST", "/hook/ha-push", strings.NewReader(`{"challenge":"`+ch+`","number":"`+num+`"}`))
	req.Header.Set("X-Updmon-Secret", sec)
	rec := httptest.NewRecorder()
	s.Callback().ServeHTTP(rec, req)
	return rec.Code
}

func TestDisabledByDefault(t *testing.T) {
	s, err := New(Config{})
	if err != nil || s != nil || s.Enabled() {
		t.Fatal("must be off unless configured")
	}
	if _, err := New(Config{WebhookURL: "http://ha/api/webhook/x", Secret: "short"}); err == nil {
		t.Fatal("short secret accepted")
	}
	if _, err := New(Config{WebhookURL: "file:///etc/passwd", Secret: secret}); err == nil {
		t.Fatal("non-http webhook accepted")
	}
}

func TestApproveWithRightNumber(t *testing.T) {
	h := newHA(t, 200)
	s, _ := New(Config{WebhookURL: h.srv.URL + "/api/webhook/abc", Secret: secret})
	ch, err := s.Start(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	right := s.Number(ch)
	if len(right) != 2 {
		t.Fatalf("number %q", right)
	}
	nums := h.last["numbers"].([]any)
	if len(nums) != 3 {
		t.Fatalf("HA should get three numbers, got %v", nums)
	}
	found := false
	for _, n := range nums {
		if n == right {
			found = true
		}
	}
	if !found {
		t.Fatal("the right number must be one of the three shown on the phone")
	}
	// Outside the list of choices the right number must not appear anywhere. (Searching the raw text
	// would trip over digits inside the random challenge id or "expires_in".)
	rest := map[string]any{}
	for k, v := range h.last {
		if k != "numbers" && k != "challenge" && k != "expires_in" {
			rest[k] = v
		}
	}
	if b, _ := json.Marshal(rest); strings.Contains(string(b), right) {
		t.Fatalf("the right number must appear among the choices only, never labelled: %s", h.raw)
	}
	if h.last["challenge"] != ch {
		t.Fatal("challenge id not sent")
	}
	if s.Poll(context.Background(), ch) != "pending" {
		t.Fatal("should be pending")
	}
	if code := callback(t, s, "wrong secret wrong secret wrong", ch, right); code != 403 {
		t.Fatalf("wrong secret: %d", code)
	}
	if s.Poll(context.Background(), ch) != "pending" {
		t.Fatal("a wrong secret must not change the state")
	}
	if code := callback(t, s, secret, ch, right); code != 204 {
		t.Fatalf("callback: %d", code)
	}
	if got := s.Poll(context.Background(), ch); got != "approved" {
		t.Fatalf("got %s", got)
	}
	if got := s.Poll(context.Background(), ch); got != "expired" {
		t.Fatalf("an approval must be collectable once, got %s", got)
	}
}

func TestWrongNumberDenies(t *testing.T) {
	h := newHA(t, 200)
	s, _ := New(Config{WebhookURL: h.srv.URL, Secret: secret})
	ch, _ := s.Start(context.Background(), "admin")
	wrong := "00"
	callback(t, s, secret, ch, wrong)
	if got := s.Poll(context.Background(), ch); got != "denied" {
		t.Fatalf("got %s", got)
	}
	// even a later right answer cannot revive it
	if code := callback(t, s, secret, ch, s.Number(ch)); code != 410 {
		t.Fatalf("burned challenge accepted: %d", code)
	}
}

func TestExpiry(t *testing.T) {
	h := newHA(t, 200)
	s, _ := New(Config{WebhookURL: h.srv.URL, Secret: secret, Expiry: 60 * time.Second})
	now := time.Now()
	s.now = func() time.Time { return now }
	ch, _ := s.Start(context.Background(), "admin")
	right := s.Number(ch)
	now = now.Add(61 * time.Second)
	if code := callback(t, s, secret, ch, right); code != 410 {
		t.Fatalf("late approval accepted: %d", code)
	}
	if got := s.Poll(context.Background(), ch); got != "expired" {
		t.Fatalf("got %s", got)
	}
}

func TestHAUnreachableOrRefusing(t *testing.T) {
	h := newHA(t, 404)
	s, _ := New(Config{WebhookURL: h.srv.URL, Secret: secret})
	if _, err := s.Start(context.Background(), "a"); err == nil {
		t.Fatal("a refusing Home Assistant must be an error")
	}
	h.srv.Close()
	if _, err := s.Start(context.Background(), "a"); err == nil {
		t.Fatal("an unreachable Home Assistant must be an error")
	}
}
