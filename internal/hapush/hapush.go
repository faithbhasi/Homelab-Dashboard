// Package hapush is the optional phone-approval second check, done through Home Assistant.
//
// Flow: the dashboard posts a challenge to a secret Home Assistant webhook. A Home Assistant
// automation (blueprint in docs/) shows an actionable notification with three numbers. You tap
// the one shown on the sign-in page; the automation calls back to the dashboard with the
// number you chose. Only the right number approves; any other number denies.
//
// The dashboard holds no Home Assistant token. It knows one webhook URL (which can only trigger
// that one automation) and one shared secret for the callback.
package hapush

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"sync"
	"time"
)

type Config struct {
	WebhookURL string        // full secret URL: https://ha.example/api/webhook/<id>
	Secret     string        // shared secret the automation sends back; at least 25 characters
	Expiry     time.Duration // default 60s
}

type challenge struct {
	number  string
	state   string // pending, approved, denied
	expires time.Time
}

type Service struct {
	cfg    Config
	client *http.Client
	mu     sync.Mutex
	m      map[string]*challenge
	now    func() time.Time
}

// New returns nil, nil when push approval is not configured (the default).
func New(cfg Config) (*Service, error) {
	if cfg.WebhookURL == "" && cfg.Secret == "" {
		return nil, nil
	}
	u, err := url.Parse(cfg.WebhookURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("the Home Assistant webhook URL must be an http or https address")
	}
	if len([]rune(cfg.Secret)) < 25 {
		return nil, errors.New("the callback secret must be at least 25 characters")
	}
	if cfg.Expiry <= 0 {
		cfg.Expiry = 60 * time.Second
	}
	return &Service{cfg: cfg, m: map[string]*challenge{}, now: time.Now,
		client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (s *Service) Enabled() bool { return s != nil }

func randNum(n int64) int64 {
	v, _ := rand.Int(rand.Reader, big.NewInt(n))
	return v.Int64()
}

// Start sends a new challenge to Home Assistant and returns its id.
func (s *Service) Start(ctx context.Context, user string) (string, error) {
	b := make([]byte, 16)
	rand.Read(b)
	id := hex.EncodeToString(b)
	// three distinct two-digit numbers; one of them is the real one
	nums := map[string]bool{}
	var list []string
	for len(list) < 3 {
		n := fmt.Sprintf("%02d", 10+randNum(90))
		if !nums[n] {
			nums[n] = true
			list = append(list, n)
		}
	}
	right := list[randNum(3)]
	body, _ := json.Marshal(map[string]any{
		"challenge": id, "numbers": list, "expires_in": int(s.cfg.Expiry.Seconds()),
		"title": "Lighthouse sign-in", "message": "Tap the number shown on the sign-in page. If you did not just sign in, ignore this.", "user": user,
	}) // note: the right number is deliberately not sent
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", errors.New("Home Assistant could not be reached")
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("Home Assistant answered %d", resp.StatusCode)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, c := range s.m { // forget old ones
		if s.now().After(c.expires.Add(time.Minute)) {
			delete(s.m, k)
		}
	}
	s.m[id] = &challenge{number: right, state: "pending", expires: s.now().Add(s.cfg.Expiry)}
	return id, nil
}

// Number is the number to show on the sign-in page.
func (s *Service) Number(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.m[id]; c != nil {
		return c.number
	}
	return ""
}

// Poll reports pending, approved, denied or expired. An approval can be collected once.
func (s *Service) Poll(_ context.Context, id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.m[id]
	if c == nil {
		return "expired"
	}
	switch {
	case c.state == "approved":
		delete(s.m, id)
		// a tap that came in time may be collected a moment late, but not long after
		if s.now().After(c.expires.Add(15 * time.Second)) {
			return "expired"
		}
		return "approved"
	case c.state == "denied":
		delete(s.m, id)
		return "denied"
	case s.now().After(c.expires):
		delete(s.m, id)
		return "expired"
	}
	return "pending"
}

// Callback is what Home Assistant calls after you tap a button: POST with header X-Updmon-Secret and
// JSON {"challenge": "...", "number": "NN"}. A deny button sends number "deny".
func (s *Service) Callback() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Updmon-Secret")), []byte(s.cfg.Secret)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct{ Challenge, Number string }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		c := s.m[in.Challenge]
		if c == nil || c.state != "pending" || s.now().After(c.expires) {
			http.Error(w, "no such pending challenge", http.StatusGone)
			return
		}
		if subtle.ConstantTimeCompare([]byte(in.Number), []byte(c.number)) == 1 {
			c.state = "approved"
		} else {
			c.state = "denied" // wrong number or explicit deny: the challenge is burned
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
