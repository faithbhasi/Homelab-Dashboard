// Package oidc is optional single sign-on through any OpenID Connect provider.
// It uses the authorization-code flow with PKCE, a random state and a nonce.
// Nobody is let in unless their subject or verified e-mail is on the allow-list:
// an empty list admits no one.
package oidc

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	coidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

type Config struct {
	Issuer       string
	ClientID     string
	ClientSecret string // may be empty for a public client; PKCE is used either way
	RedirectURL  string // https://dashboard.example/login/oidc/callback
	Allowed      []string
	Secure       bool
	Scopes       []string
}

type Provider struct {
	cfg  Config
	mu   sync.Mutex
	oa   *oauth2.Config
	ver  *coidc.IDTokenVerifier
	http *http.Client
}

// New returns nil when no issuer is configured (the default: SSO is off).
func New(cfg Config) (*Provider, error) {
	if cfg.Issuer == "" {
		return nil, nil
	}
	if cfg.ClientID == "" || cfg.RedirectURL == "" {
		return nil, errors.New("single sign-on needs a client ID and a redirect URL")
	}
	n := 0
	for _, a := range cfg.Allowed {
		if strings.TrimSpace(a) != "" {
			n++
		}
	}
	if n == 0 {
		return nil, errors.New("single sign-on needs an allow-list of subjects or e-mail addresses, otherwise no one could sign in")
	}
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{coidc.ScopeOpenID, "email"}
	}
	return &Provider{cfg: cfg, http: &http.Client{Timeout: 15 * time.Second}}, nil
}

func (p *Provider) Enabled() bool { return p != nil }

// discover runs lazily so a provider that is down at start-up does not stop the dashboard.
func (p *Provider) discover(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.oa != nil {
		return nil
	}
	ctx = coidc.ClientContext(ctx, p.http)
	pr, err := coidc.NewProvider(ctx, p.cfg.Issuer)
	if err != nil {
		return err
	}
	p.oa = &oauth2.Config{ClientID: p.cfg.ClientID, ClientSecret: p.cfg.ClientSecret, Endpoint: pr.Endpoint(), RedirectURL: p.cfg.RedirectURL, Scopes: p.cfg.Scopes}
	p.ver = pr.Verifier(&coidc.Config{ClientID: p.cfg.ClientID})
	return nil
}

const cookie = "updmon_oidc"

func rnd() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// StartURL begins a sign-in. State, nonce and the PKCE verifier travel in a short-lived cookie.
func (p *Provider) StartURL(w http.ResponseWriter, r *http.Request) (string, error) {
	return p.start(w, r, false)
}

// StartReauth asks the provider to sign the person in again (prompt=login, max_age=0). The caller uses a
// successful Finish as a fresh confirmation for arming and scheduling.
func (p *Provider) StartReauth(w http.ResponseWriter, r *http.Request) (string, error) {
	return p.start(w, r, true)
}

func (p *Provider) start(w http.ResponseWriter, r *http.Request, reauth bool) (string, error) {
	if err := p.discover(r.Context()); err != nil {
		return "", err
	}
	state, nonce, verifier := rnd(), rnd(), oauth2.GenerateVerifier()
	mode := "l"
	opts := []oauth2.AuthCodeOption{coidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)}
	if reauth {
		mode = "r"
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "login"), oauth2.SetAuthURLParam("max_age", "0"))
	}
	http.SetCookie(w, &http.Cookie{Name: cookie, Value: state + "." + nonce + "." + verifier + "." + mode, Path: "/login/oidc", MaxAge: 600,
		HttpOnly: true, Secure: p.cfg.Secure, SameSite: http.SameSiteLaxMode}) // Lax: the provider redirects back cross-site
	return p.oa.AuthCodeURL(state, opts...), nil
}

// Reauth reports whether the sign-in in progress (read before Finish) was started with StartReauth.
func (p *Provider) Reauth(r *http.Request) bool {
	c, err := r.Cookie(cookie)
	return err == nil && strings.HasSuffix(c.Value, ".r")
}

// MaxAuthAge is how old the provider's own sign-in may be for a re-authentication to count.
const MaxAuthAge = 5 * time.Minute

// Finish completes the sign-in and returns the subject.
func (p *Provider) Finish(w http.ResponseWriter, r *http.Request) (string, error) {
	c, err := r.Cookie(cookie)
	http.SetCookie(w, &http.Cookie{Name: cookie, Path: "/login/oidc", MaxAge: -1, HttpOnly: true, Secure: p.cfg.Secure})
	if err != nil {
		return "", errors.New("the sign-in expired or was started in another browser")
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 4 {
		return "", errors.New("malformed sign-in state")
	}
	state, nonce, verifier, reauth := parts[0], parts[1], parts[2], parts[3] == "r"
	if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("state")), []byte(state)) != 1 {
		return "", errors.New("state mismatch")
	}
	if e := r.URL.Query().Get("error"); e != "" {
		return "", errors.New("the provider refused: " + e)
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		return "", errors.New("no code returned")
	}
	if err := p.discover(r.Context()); err != nil {
		return "", err
	}
	ctx := coidc.ClientContext(r.Context(), p.http)
	tok, err := p.oa.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return "", errors.New("code exchange failed")
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return "", errors.New("the provider returned no ID token")
	}
	idt, err := p.ver.Verify(ctx, raw)
	if err != nil {
		return "", errors.New("the ID token did not verify")
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(nonce)) != 1 {
		return "", errors.New("nonce mismatch")
	}
	var claims struct {
		Email         string  `json:"email"`
		EmailVerified bool    `json:"email_verified"`
		AuthTime      float64 `json:"auth_time"`
	}
	idt.Claims(&claims)
	if reauth && claims.AuthTime <= 0 { // OpenID Connect requires it here (max_age was sent); without it an old session looks fresh
		return "", errors.New("the provider does not say when you signed in (auth_time), so this cannot count as a fresh confirmation")
	}
	if reauth && time.Since(time.Unix(int64(claims.AuthTime), 0)) > MaxAuthAge {
		return "", errors.New("the provider did not ask you to sign in again")
	}
	for _, a := range p.cfg.Allowed {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if a == idt.Subject || (claims.EmailVerified && strings.EqualFold(a, claims.Email)) {
			return idt.Subject, nil
		}
	}
	return "", errors.New("this account is not on the allow-list")
}
