package oidc

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

type idp struct {
	srv        *httptest.Server
	key        *rsa.PrivateKey
	sub        string
	email      string
	verified   bool
	nonceOver  string // if set, the token carries this nonce instead
	challenge  string
	nonce      string
	pkceOK     bool
	noAuthTime bool          // the provider does not say when the person signed in
	age        time.Duration // how long ago the person signed in at the provider
}

func (p *idp) authTime() int64 { return time.Now().Add(-p.age).Unix() }

func newIdP(t *testing.T) *idp {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	p := &idp{key: k, sub: "user-1", email: "me@example.org", verified: true}
	mux := http.NewServeMux()
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"issuer": p.srv.URL, "authorization_endpoint": p.srv.URL + "/auth", "token_endpoint": p.srv.URL + "/token",
			"jwks_uri": p.srv.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &k.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		p.pkceOK = base64.RawURLEncoding.EncodeToString(sum[:]) == p.challenge
		nonce := p.nonce
		if p.nonceOver != "" {
			nonce = p.nonceOver
		}
		claims := map[string]any{"nonce": nonce, "email": p.email, "email_verified": p.verified, "auth_time": p.authTime()}
		if p.noAuthTime {
			delete(claims, "auth_time")
		}
		sg, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: p.key, KeyID: "k1"}}, (&jose.SignerOptions{}).WithType("JWT"))
		raw, _ := jwt.Signed(sg).Claims(jwt.Claims{Issuer: p.srv.URL, Subject: p.sub, Audience: jwt.Audience{"updmon"}, IssuedAt: jwt.NewNumericDate(time.Now()), Expiry: jwt.NewNumericDate(time.Now().Add(time.Hour))}).
			Claims(claims).Serialize()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"access_token": "x", "token_type": "Bearer", "id_token": raw})
	})
	return p
}

func provider(t *testing.T, p *idp, allowed ...string) *Provider {
	pr, err := New(Config{Issuer: p.srv.URL, ClientID: "updmon", RedirectURL: "https://dash/login/oidc/callback", Allowed: allowed})
	if err != nil {
		t.Fatal(err)
	}
	return pr
}

// login runs start + callback and returns the subject or error.
func login(t *testing.T, pr *Provider, p *idp, mutate func(q url.Values)) (string, error) {
	rec := httptest.NewRecorder()
	to, err := pr.StartURL(rec, httptest.NewRequest("GET", "/login/oidc", nil))
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(to)
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" || q.Get("nonce") == "" {
		t.Fatalf("missing PKCE/state/nonce in %s", to)
	}
	p.challenge, p.nonce = q.Get("code_challenge"), q.Get("nonce")
	cb := url.Values{"code": {"abc"}, "state": {q.Get("state")}}
	if mutate != nil {
		mutate(cb)
	}
	req := httptest.NewRequest("GET", "/login/oidc/callback?"+cb.Encode(), nil)
	for _, c := range rec.Result().Cookies() {
		req.AddCookie(c)
	}
	return pr.Finish(httptest.NewRecorder(), req)
}

func TestSignInAllowed(t *testing.T) {
	p := newIdP(t)
	sub, err := login(t, provider(t, p, "user-1"), p, nil)
	if err != nil || sub != "user-1" {
		t.Fatalf("got %q %v", sub, err)
	}
	if !p.pkceOK {
		t.Fatal("PKCE verifier did not match the challenge")
	}
}

func TestAllowByVerifiedEmailOnly(t *testing.T) {
	p := newIdP(t)
	if sub, err := login(t, provider(t, p, "ME@example.org"), p, nil); err != nil || sub != "user-1" {
		t.Fatalf("verified email: %q %v", sub, err)
	}
	p.verified = false
	if _, err := login(t, provider(t, p, "me@example.org"), p, nil); err == nil {
		t.Fatal("an unverified e-mail must not be accepted")
	}
}

func TestRefusals(t *testing.T) {
	p := newIdP(t)
	if _, err := login(t, provider(t, p, "someone-else"), p, nil); err == nil || !strings.Contains(err.Error(), "allow-list") {
		t.Fatalf("not on list: %v", err)
	}
	if _, err := login(t, provider(t, p, "user-1"), p, func(q url.Values) { q.Set("state", "forged") }); err == nil {
		t.Fatal("forged state accepted")
	}
	p.nonceOver = "replayed-nonce"
	if _, err := login(t, provider(t, p, "user-1"), p, nil); err == nil || !strings.Contains(err.Error(), "nonce") {
		t.Fatalf("wrong nonce: %v", err)
	}
	p.nonceOver = ""
	// no cookie: started in another browser
	pr := provider(t, p, "user-1")
	if _, err := pr.Finish(httptest.NewRecorder(), httptest.NewRequest("GET", "/login/oidc/callback?code=a&state=b", nil)); err == nil {
		t.Fatal("callback without the start cookie accepted")
	}
	// provider-side error
	if _, err := login(t, pr, p, func(q url.Values) { q.Set("error", "access_denied") }); err == nil {
		t.Fatal("provider error accepted")
	}
}

func TestForgedTokenSignature(t *testing.T) {
	p := newIdP(t)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	p.key = other // tokens are now signed with a key that is not in the published JWKS
	if _, err := login(t, provider(t, p, "user-1"), p, nil); err == nil {
		t.Fatal("token signed with an unpublished key accepted")
	}
}

func TestConfigSafety(t *testing.T) {
	if pr, err := New(Config{}); pr != nil || err != nil || pr.Enabled() {
		t.Fatal("off by default")
	}
	if _, err := New(Config{Issuer: "https://x", ClientID: "a", RedirectURL: "https://y"}); err == nil {
		t.Fatal("an empty allow-list must be refused")
	}
	if _, err := New(Config{Issuer: "https://x", ClientID: "a", RedirectURL: "https://y", Allowed: []string{"", " "}}); err == nil {
		t.Fatal("an allow-list of blanks must be refused")
	}
}

func TestReauthAsksProviderToPromptAndRejectsStaleSignIn(t *testing.T) {
	p := newIdP(t)
	pr := provider(t, p, "user-1")
	run := func() (string, error, bool) {
		rec := httptest.NewRecorder()
		to, err := pr.StartReauth(rec, httptest.NewRequest("GET", "/reauth", nil))
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(to)
		q := u.Query()
		if q.Get("prompt") != "login" || q.Get("max_age") != "0" {
			t.Fatalf("a re-authentication must force a new sign-in: %s", to)
		}
		p.challenge, p.nonce = q.Get("code_challenge"), q.Get("nonce")
		req := httptest.NewRequest("GET", "/login/oidc/callback?"+url.Values{"code": {"abc"}, "state": {q.Get("state")}}.Encode(), nil)
		for _, c := range rec.Result().Cookies() {
			req.AddCookie(c)
		}
		was := pr.Reauth(req)
		sub, err := pr.Finish(httptest.NewRecorder(), req)
		return sub, err, was
	}
	if sub, err, was := run(); err != nil || sub != "user-1" || !was {
		t.Fatalf("fresh re-authentication: %q %v %v", sub, err, was)
	}
	p.age = time.Hour // the provider reused an old session instead of asking
	if _, err, _ := run(); err == nil {
		t.Fatal("a sign-in an hour old must not count as a confirmation")
	}
	p.age, p.noAuthTime = 0, true // it may have reused an old session: there is no way to tell
	if _, err, _ := run(); err == nil {
		t.Fatal("a sign-in of unknown age must not count as a confirmation")
	}
	if sub, err := login(t, pr, p, nil); err != nil || sub != "user-1" {
		t.Fatalf("an ordinary sign-in does not need the time: %q %v", sub, err)
	}
	// a normal sign-in is not a re-authentication
	rec := httptest.NewRecorder()
	pr.StartURL(rec, httptest.NewRequest("GET", "/login/oidc", nil))
	req := httptest.NewRequest("GET", "/x", nil)
	for _, c := range rec.Result().Cookies() {
		req.AddCookie(c)
	}
	if pr.Reauth(req) {
		t.Fatal("plain sign-in marked as reauth")
	}
}
