// Package auth: proof-of-concept pieces of the add-on's sign-in design.
package auth

import (
	"runtime/debug"
	"sync"

	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// MinSecretRunes is the add-on's rule: refuse anything shorter than 25 characters.
const MinSecretRunes = 25

func CheckLength(secret string) error {
	if n := utf8.RuneCountInString(secret); n < MinSecretRunes {
		return fmt.Errorf("must be at least %d characters (got %d); spaces are allowed", MinSecretRunes, n)
	}
	return nil
}

// TOTP implements RFC 6238 (SHA-1, 30 s step) in a few lines; no dependency needed.
func TOTP(secret []byte, unix int64, digits int) string {
	var c [8]byte
	binary.BigEndian.PutUint64(c[:], uint64(unix/30))
	m := hmac.New(sha1.New, secret)
	m.Write(c[:])
	h := m.Sum(nil)
	o := h[len(h)-1] & 0xf
	code := binary.BigEndian.Uint32(h[o:o+4]) & 0x7fffffff
	mod := uint32(1)
	for i := 0; i < digits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, code%mod)
}

// VerifyTOTP accepts the current step and one either side (clock drift), in constant time.
// It returns the matched step so the caller can refuse to accept the same step twice.
func VerifyTOTP(secret []byte, unix int64, code string) (step int64, ok bool) {
	for d := int64(-1); d <= 1; d++ {
		t := unix + d*30
		if subtle.ConstantTimeCompare([]byte(TOTP(secret, t, 6)), []byte(code)) == 1 {
			return t / 30, true
		}
	}
	return 0, false
}

func NewTOTPSecret() ([]byte, string) {
	b := make([]byte, 20)
	rand.Read(b)
	return b, base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}

// ProvisioningURI is what the QR code encodes for Google/Microsoft Authenticator.
func ProvisioningURI(issuer, account, b32 string) string {
	return fmt.Sprintf("otpauth://totp/%s:%s?secret=%s&issuer=%s&algorithm=SHA1&digits=6&period=30", issuer, account, b32, issuer)
}

// Params for argon2id. OWASP's minimum is m=19 MiB, t=2, p=1.
type Params struct{ MemKiB, Time uint32 }

var Default = Params{MemKiB: 19 * 1024, Time: 2}

// hashMu allows one argon2 computation at a time. Each one needs MemKiB of RAM,
// so a flood of login attempts must queue instead of exhausting memory.
var hashMu sync.Mutex

func derive(pw string, salt []byte, p Params) []byte {
	hashMu.Lock()
	defer hashMu.Unlock()
	k := argon2.IDKey([]byte(pw), salt, p.Time, p.MemKiB, 1, 32)
	debug.FreeOSMemory() // hand the 19 MiB back so idle RSS stays small
	return k
}

func Hash(pw string, p Params) (salt, key []byte) {
	salt = make([]byte, 16)
	rand.Read(salt)
	return salt, derive(pw, salt, p)
}

func Verify(pw string, salt, want []byte, p Params) bool {
	return subtle.ConstantTimeCompare(derive(pw, salt, p), want) == 1
}

var dummySalt = []byte("updmon-dummy-salt")

// BurnHash spends the same time as a real check, so an unknown user name is not
// distinguishable from a wrong password by timing.
func BurnHash(pw string, p Params) { derive(pw, dummySalt, p) }

var ErrLocked = errors.New("too many attempts")

// DecodeTOTPSecret reverses the base32 form shown to the user.
func DecodeTOTPSecret(b32 string) ([]byte, error) {
	return base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.ReplaceAll(b32, " ", "")))
}
