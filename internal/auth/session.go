package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"rsc.io/qr"
)

// MinPasswordRunes is the dashboard password minimum. (The 25-character rule in
// auth.go applies to credentials for the systems being monitored.)
const MinPasswordRunes = 12

func CheckPassword(pw string) error {
	if n := utf8.RuneCountInString(pw); n < MinPasswordRunes {
		return fmt.Errorf("use at least %d characters; a few random words with spaces works well", MinPasswordRunes)
	}
	return nil
}

// NewToken returns a random cookie token and the id under which it is stored
// (its SHA-256), so a stolen database cannot be turned into valid cookies.
func NewToken() (token, id string) {
	b := make([]byte, 32)
	rand.Read(b)
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, TokenID(token)
}

func TokenID(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func EqualConst(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// NewBackupCodes returns n one-time codes to show once, and their hashes to store.
func NewBackupCodes(n int) (codes, hashes []string) {
	enc := base32.StdEncoding.WithPadding(base32.NoPadding)
	for i := 0; i < n; i++ {
		b := make([]byte, 8)
		rand.Read(b)
		s := strings.ToLower(enc.EncodeToString(b))[:12]
		c := s[:4] + "-" + s[4:8] + "-" + s[8:12]
		codes = append(codes, c)
		hashes = append(hashes, hashCode(c))
	}
	return
}

func hashCode(c string) string {
	c = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(c), "-", ""))
	h := sha256.Sum256([]byte("updmon-backup:" + c))
	return hex.EncodeToString(h[:])
}

// UseBackupCode checks code against the stored hashes and returns the hashes that
// remain. A code works once.
func UseBackupCode(hashes []string, code string) (remaining []string, ok bool) {
	want := hashCode(code)
	for _, h := range hashes {
		if !ok && EqualConst(h, want) {
			ok = true
			continue
		}
		remaining = append(remaining, h)
	}
	return remaining, ok
}

// QRPNG renders content as a QR code PNG for an authenticator app.
func QRPNG(content string) ([]byte, error) {
	c, err := qr.Encode(content, qr.M)
	if err != nil {
		return nil, err
	}
	c.Scale = 6
	return c.PNG(), nil
}

// Limiter locks a key out after too many failures in a window.
type Limiter struct {
	mu       sync.Mutex
	max      int
	window   time.Duration
	lockFor  time.Duration
	failures map[string][]time.Time
	locked   map[string]time.Time
	now      func() time.Time
}

func NewLimiter(max int, window, lockFor time.Duration) *Limiter {
	return &Limiter{max: max, window: window, lockFor: lockFor, failures: map[string][]time.Time{}, locked: map[string]time.Time{}, now: time.Now}
}

// Allow returns ErrLocked while the key is locked out.
func (l *Limiter) Allow(key string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.allow(key)
}

// Count counts one use of key, unless it is locked out. It is Allow and Fail in one step, for what is limited however
// it ends.
func (l *Limiter) Count(key string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.allow(key); err != nil {
		return err
	}
	l.fail(key)
	return nil
}

func (l *Limiter) allow(key string) error {
	if until, ok := l.locked[key]; ok {
		if l.now().Before(until) {
			return fmt.Errorf("%w: try again in %d minutes", ErrLocked, int(until.Sub(l.now()).Minutes())+1)
		}
		delete(l.locked, key)
		delete(l.failures, key)
	}
	return nil
}

// Fail records a failure and reports whether this one triggered a lockout.
func (l *Limiter) Fail(key string) (lockedNow bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.fail(key)
}

func (l *Limiter) fail(key string) (lockedNow bool) {
	now := l.now()
	var keep []time.Time
	for _, t := range l.failures[key] {
		if now.Sub(t) < l.window {
			keep = append(keep, t)
		}
	}
	keep = append(keep, now)
	if _, known := l.failures[key]; !known && len(l.failures) >= maxTracked {
		l.makeRoom(now)
	}
	l.failures[key] = keep
	if len(keep) >= l.max {
		l.locked[key] = now.Add(l.lockFor)
		return true
	}
	return false
}

// maxTracked bounds the limiter's memory: keys are attacker-supplied (user names), so without
// a cap a flood of made-up names would grow the maps for as long as it lasts.
const maxTracked = 4096

// makeRoom drops expired entries and, if the table is still full, one entry that is not locked.
func (l *Limiter) makeRoom(now time.Time) {
	for k, fs := range l.failures {
		if until, locked := l.locked[k]; locked {
			if now.After(until) {
				delete(l.locked, k)
				delete(l.failures, k)
			}
			continue
		}
		if len(fs) == 0 || now.Sub(fs[len(fs)-1]) >= l.window {
			delete(l.failures, k)
		}
	}
	if len(l.failures) < maxTracked {
		return
	}
	for k := range l.failures {
		if _, locked := l.locked[k]; !locked {
			delete(l.failures, k)
			return
		}
	}
}

func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, key)
	delete(l.locked, key)
}

var _ = errors.New
