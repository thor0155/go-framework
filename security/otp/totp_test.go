package otp

import (
	"encoding/base32"
	"strings"
	"testing"
	"time"

	potp "github.com/pquerna/otp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

	k, err := potp.NewKeyFromURL(uri)
	require.NoError(t, err)
	assert.Equal(t, "Slot Demo", k.Issuer())
	assert.Equal(t, "ann@example.com", k.AccountName())
	assert.Equal(t, secret, k.Secret())
	assert.Equal(t, uint64(TOTPPeriod), k.Period())
	assert.Equal(t, potp.DigitsSix, k.Digits())
	assert.Equal(t, potp.AlgorithmSHA1, k.Algorithm())

	_, err = TOTPURI("Slot Demo", "ann@example.com", "not base32!")
	assert.Error(t, err, "a secret that is not base32")
	_, err = TOTPURI("", "ann@example.com", secret)
	assert.Error(t, err, "no issuer")
}
