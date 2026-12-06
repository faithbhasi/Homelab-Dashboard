package auth

import (
	"strings"
	"testing"
)

func TestTOTPRFC6238Vectors(t *testing.T) {
	secret := []byte("12345678901234567890") // RFC 6238 appendix B, SHA-1
	for unix, want := range map[int64]string{59: "94287082", 1111111109: "07081804", 1111111111: "14050471", 1234567890: "89005924", 2000000000: "69279037", 20000000000: "65353130"} {
		if got := TOTP(secret, unix, 8); got != want {
			t.Errorf("t=%d got %s want %s", unix, got, want)
		}
	}
}

func TestVerifyWindowAndReplayStep(t *testing.T) {
	s := []byte("12345678901234567890")
	code := TOTP(s, 1000, 6)
	if step, ok := VerifyTOTP(s, 1000+29, code); !ok || step != 1000/30 {
		t.Fatal("same step must verify")
	}
	if _, ok := VerifyTOTP(s, 1000+30*3, code); ok {
		t.Fatal("code 3 steps old must fail")
	}
	if _, ok := VerifyTOTP(s, 1000, "000000"); ok && code != "000000" {
		t.Fatal("wrong code accepted")
	}
}

func TestLengthRule(t *testing.T) {
	for pw, ok := range map[string]bool{
		"short":                        false,
		"correct horse battery staple": true, // spaces allowed, 28 chars
		strings.Repeat("x", 24):        false,
		strings.Repeat("x", 25):        true,
		"пароль-пароль-пароль-пароль-ab":      true, // counted in characters, not bytes
		"36-char-proxmox-token-secret-uuid!!": true,
	} {
		if (CheckLength(pw) == nil) != ok {
			t.Errorf("%q: want ok=%v", pw, ok)
		}
	}
}

func TestHashRoundTrip(t *testing.T) {
	pw := "correct horse battery staple"
	salt, key := Hash(pw, Default)
	if !Verify(pw, salt, key, Default) || Verify(pw+"x", salt, key, Default) {
		t.Fatal("verify")
	}
}
