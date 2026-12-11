package security

import (
	"bytes"
	"encoding/base32"
	"strings"
	"testing"
	"time"
)

func TestPasswordHashAndVerify(t *testing.T) {
	h, err := HashPassword("correct horse 1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected hash format: %s", h)
	}
	if ok, err := VerifyPassword(h, "correct horse 1"); err != nil || !ok {
		t.Fatalf("verify correct password: ok=%v err=%v", ok, err)
	}
	if ok, _ := VerifyPassword(h, "wrong horse 1"); ok {
		t.Fatal("wrong password verified")
	}
	if h2, _ := HashPassword("correct horse 1"); h2 == h {
		t.Fatal("two hashes of the same password must differ (salt)")
	}
	if _, err := VerifyPassword("$bcrypt$xx", "x"); err == nil {
		t.Fatal("malformed hash accepted")
	}
}

func TestPasswordPolicy(t *testing.T) {
	cases := map[string]bool{
		"abc12345":               true,
		"短密碼但夠長了1234":            true,
		"abcdefgh":               false, // no digit
		"12345678":               false, // no letter
		"ab1":                    false, // too short
		strings.Repeat("a1", 65): false, // too long
	}
	for pw, want := range cases {
		if got := ValidatePasswordPolicy(pw); got != want {
			t.Errorf("policy(%q) = %v, want %v", pw, got, want)
		}
	}
}

// RFC 6238 appendix B test vectors (SHA1, secret "12345678901234567890"),
// truncated to 6 digits.
func TestTOTPRFCVectors(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	vectors := map[int64]string{
		59:          "287082",
		1111111109:  "081804",
		1111111111:  "050471",
		1234567890:  "005924",
		2000000000:  "279037",
		20000000000: "353130",
	}
	for unix, want := range vectors {
		got, err := TOTPCode(secret, unix/TOTPPeriod)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("t=%d: got %s, want %s", unix, got, want)
		}
	}
}

func TestVerifyTOTPSkewAndStep(t *testing.T) {
	secret, _ := NewTOTPSecret()
	now := time.Unix(1_800_000_000, 0)
	cur := TOTPStep(now)
	for _, d := range []int64{-1, 0, 1} {
		code, _ := TOTPCode(secret, cur+d)
		step, ok := VerifyTOTP(secret, code, now)
		if !ok || step != cur+d {
			t.Errorf("drift %d: ok=%v step=%d", d, ok, step)
		}
	}
	old, _ := TOTPCode(secret, cur-2)
	if _, ok := VerifyTOTP(secret, old, now); ok {
		t.Error("code two steps old accepted")
	}
	if _, ok := VerifyTOTP(secret, "12345", now); ok {
		t.Error("short code accepted")
	}
}

func TestSecretBox(t *testing.T) {
	key, _ := RandomBytes(32)
	box, err := NewSecretBox(key)
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := box.Seal([]byte("JBSWY3DPEHPK3PXP"))
	opened, err := box.Open(sealed)
	if err != nil || !bytes.Equal(opened, []byte("JBSWY3DPEHPK3PXP")) {
		t.Fatalf("round trip failed: %v", err)
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := box.Open(sealed); err == nil {
		t.Fatal("tampered data opened")
	}
	if _, err := NewSecretBox(key[:16]); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestRandomDigits(t *testing.T) {
	code, err := RandomDigits(6)
	if err != nil || len(code) != 6 {
		t.Fatalf("code=%q err=%v", code, err)
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			t.Fatalf("non-digit in %q", code)
		}
	}
}
