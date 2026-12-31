package auth

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBackupCodesWorkOnce(t *testing.T) {
	codes, hashes := NewBackupCodes(10)
	if len(codes) != 10 || len(hashes) != 10 || len(codes[0]) != 14 {
		t.Fatal(codes[0])
	}
	rem, ok := UseBackupCode(hashes, strings.ToUpper(codes[3])) // case-insensitive
	if !ok || len(rem) != 9 {
		t.Fatal("first use must work")
	}
	if _, ok := UseBackupCode(rem, codes[3]); ok {
		t.Fatal("a backup code must work only once")
	}
	if _, ok := UseBackupCode(rem, "aaaa-bbbb-cccc"); ok {
		t.Fatal("wrong code accepted")
	}
	// codes are not stored in the clear
	for _, h := range hashes {
		for _, c := range codes {
			if strings.Contains(h, strings.ReplaceAll(c, "-", "")) {
				t.Fatal("hash leaks code")
			}
		}
	}
}

func TestTokensAreHashedAndUnique(t *testing.T) {
	a, ida := NewToken()
	b, _ := NewToken()
	if a == b || TokenID(a) != ida || ida == a || len(ida) != 64 {
		t.Fatal("token handling")
	}
}

func TestLimiterLocksAndRecovers(t *testing.T) {
	l := NewLimiter(3, time.Minute, 10*time.Minute)
	now := time.Now()
	l.now = func() time.Time { return now }
	for i := 0; i < 2; i++ {
		if l.Fail("ip") {
			t.Fatal("too early")
		}
	}
	if !l.Fail("ip") {
		t.Fatal("third failure must lock")
	}
	if err := l.Allow("ip"); !errors.Is(err, ErrLocked) {
		t.Fatal(err)
	}
	if err := l.Allow("other"); err != nil {
		t.Fatal("other keys unaffected")
	}
	now = now.Add(11 * time.Minute)
	if err := l.Allow("ip"); err != nil {
		t.Fatal("lock must expire:", err)
	}
	// failures outside the window do not count
	l.Fail("w")
	l.Fail("w")
	now = now.Add(2 * time.Minute)
	if l.Fail("w") {
		t.Fatal("old failures must age out")
	}
	l.Fail("r")
	l.Reset("r")
	l.Fail("r")
	l.Fail("r")
	if l.Fail("x") {
		t.Fatal("x")
	}
}

func TestPasswordPolicyAndQR(t *testing.T) {
	if CheckPassword("", 1) == nil || CheckPassword("a", 1) != nil || CheckPassword("short", 6) == nil || CheckPassword("пароль", 6) != nil {
		t.Fatal("policy")
	}
	png, err := QRPNG(ProvisioningURI("updmon", "admin", "JBSWY3DPEHPK3PXP"))
	if err != nil || !bytes.HasPrefix(png, []byte("\x89PNG")) || len(png) < 200 {
		t.Fatal(err, len(png))
	}
}
