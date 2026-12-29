package security

import (
	"encoding/base32"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPasswordHashAndVerify(t *testing.T) {
	h, err := HashPassword("correct horse 1")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$"), "hash format: %s", h)

	ok, err := VerifyPassword(h, "correct horse 1")
	require.NoError(t, err)
	assert.True(t, ok, "the right password")

	ok, _ = VerifyPassword(h, "wrong horse 1")
	assert.False(t, ok, "a wrong password")

	h2, _ := HashPassword("correct horse 1")
	assert.NotEqual(t, h, h2, "two hashes of the same password differ (salt)")

	_, err = VerifyPassword("$bcrypt$xx", "x")
	assert.Error(t, err, "a malformed hash")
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
		assert.Equal(t, want, ValidatePasswordPolicy(pw), "policy(%q)", pw)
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
		require.NoError(t, err)
		assert.Equal(t, want, got, "t=%d", unix)
	}
}

func TestVerifyTOTPSkewAndStep(t *testing.T) {
	secret, _ := NewTOTPSecret()
	now := time.Unix(1_800_000_000, 0)
	cur := TOTPStep(now)
	for _, d := range []int64{-1, 0, 1} {
		code, _ := TOTPCode(secret, cur+d)
		step, ok := VerifyTOTP(secret, code, now)
		assert.True(t, ok, "drift %d", d)
		assert.Equal(t, cur+d, step, "drift %d", d)
	}
	old, _ := TOTPCode(secret, cur-2)
	_, ok := VerifyTOTP(secret, old, now)
	assert.False(t, ok, "a code two steps old")
	_, ok = VerifyTOTP(secret, "12345", now)
	assert.False(t, ok, "a short code")
}

// The URI an authenticator app imports: the issuer, the account and the
// secret, with the parameters TOTPCode uses.
func TestTOTPURI(t *testing.T) {
	secret, err := NewTOTPSecret()
	require.NoError(t, err)
	uri, err := TOTPURI("Slot Demo", "ann@example.com", strings.ToLower(secret))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(uri, "otpauth://totp/"), uri)

	k, err := otp.NewKeyFromURL(uri)
	require.NoError(t, err)
	assert.Equal(t, "Slot Demo", k.Issuer())
	assert.Equal(t, "ann@example.com", k.AccountName())
	assert.Equal(t, secret, k.Secret())
	assert.Equal(t, uint64(TOTPPeriod), k.Period())
	assert.Equal(t, otp.DigitsSix, k.Digits())
	assert.Equal(t, otp.AlgorithmSHA1, k.Algorithm())

	_, err = TOTPURI("Slot Demo", "ann@example.com", "not base32!")
	assert.Error(t, err, "a secret that is not base32")
	_, err = TOTPURI("", "ann@example.com", secret)
	assert.Error(t, err, "no issuer")
}

func TestSecretBox(t *testing.T) {
	key, _ := RandomBytes(32)
	box, err := NewSecretBox(key)
	require.NoError(t, err)
	sealed, _ := box.Seal([]byte("JBSWY3DPEHPK3PXP"))
	opened, err := box.Open(sealed)
	require.NoError(t, err)
	assert.Equal(t, []byte("JBSWY3DPEHPK3PXP"), opened)

	sealed[len(sealed)-1] ^= 1
	_, err = box.Open(sealed)
	assert.Error(t, err, "tampered data")
	_, err = NewSecretBox(key[:16])
	assert.Error(t, err, "a short key")
}

func TestRandomDigits(t *testing.T) {
	code, err := RandomDigits(6)
	require.NoError(t, err)
	assert.Regexp(t, `^[0-9]{6}$`, code)
}
