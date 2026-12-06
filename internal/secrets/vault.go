package secrets

import (
	"errors"
	"sync"
	"time"
)

// ErrNoCredential means no unexpired admin credential is held for the key.
var ErrNoCredential = errors.New("no admin credential held (it was never entered, expired, or the app restarted): unlock again")

type entry struct {
	secret  []byte
	expires time.Time
}

// Vault holds admin credentials in memory only. Nothing here is ever written to
// disk, and everything is wiped when a job finishes, on expiry, or on shutdown.
// A restart of the process loses everything, by design.
type Vault struct {
	mu sync.RWMutex
	m  map[string]*entry
	// now is replaceable in tests
	now func() time.Time
}

func NewVault() *Vault { return &Vault{m: map[string]*entry{}, now: time.Now} }

// Put stores a copy of secret under key for at most ttl. The caller should zero its own copy.
func (v *Vault) Put(key string, secret []byte, ttl time.Duration) {
	cp := make([]byte, len(secret))
	copy(cp, secret)
	lockMem(cp)
	v.mu.Lock()
	defer v.mu.Unlock()
	if old := v.m[key]; old != nil {
		wipe(old.secret)
	}
	v.m[key] = &entry{secret: cp, expires: v.now().Add(ttl)}
}

// With calls f with the secret. f must not keep or copy it beyond the call.
// In a binary built with GOEXPERIMENT=runtimesecret, temporaries used by f are erased.
func (v *Vault) With(key string, f func(secret []byte) error) (err error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	e := v.m[key]
	if e == nil || !v.now().Before(e.expires) {
		return ErrNoCredential
	}
	Do(func() { err = f(e.secret) })
	return err
}

func (v *Vault) Has(key string) bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	e := v.m[key]
	return e != nil && v.now().Before(e.expires)
}

// Expires reports when the credential for key lapses (zero if none).
func (v *Vault) Expires(key string) time.Time {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if e := v.m[key]; e != nil {
		return e.expires
	}
	return time.Time{}
}

func (v *Vault) Wipe(key string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if e := v.m[key]; e != nil {
		wipe(e.secret)
		delete(v.m, key)
	}
}

func (v *Vault) WipeAll() {
	v.mu.Lock()
	defer v.mu.Unlock()
	for k, e := range v.m {
		wipe(e.secret)
		delete(v.m, k)
	}
}

// Reap wipes expired entries. Run it from a ticker.
func (v *Vault) Reap() {
	v.mu.Lock()
	defer v.mu.Unlock()
	for k, e := range v.m {
		if !v.now().Before(e.expires) {
			wipe(e.secret)
			delete(v.m, k)
		}
	}
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
	unlockMem(b)
}

// Zero overwrites b. Use it on any []byte that held a secret.
func Zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
