package otp

import (
	"encoding/base32"
	"strings"
	"time"

	"github.com/thor0155/go-framework/security"

	"github.com/cockroachdb/errors"
	potp "github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

// TOTP per RFC 6238 with the parameters authenticator apps expect:
// HMAC-SHA1, 6 digits, 30-second steps. The algorithm is
// github.com/pquerna/otp's; this file fixes its parameters and adds the
// matched step, which callers record to reject a replay.
const (
	TOTPDigits = 6
	TOTPPeriod = 30
	// totpSkew accepts one step before and after the current one (clock drift).
	totpSkew = 1
)

var (
	b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

	totpOpts = totp.ValidateOpts{Period: TOTPPeriod, Digits: potp.DigitsSix, Algorithm: potp.AlgorithmSHA1}
)

// NewTOTPSecret returns a random 160-bit secret, base32 encoded (no padding),
// the size RFC 4226 recommends and authenticator apps take.
func NewTOTPSecret() (string, error) {
	b, err := security.RandomBytes(20)
	if err != nil {
		return "", err
	}
	return b32.EncodeToString(b), nil
}

// TOTPURI builds the otpauth:// URI that authenticator apps import (usually
// as a QR code). issuer and account must not be empty.
func TOTPURI(issuer, account, secret string) (string, error) {
	key, err := decodeTOTPSecret(secret)
	if err != nil {
		return "", err
	}
	k, err := totp.Generate(totp.GenerateOpts{Issuer: issuer, AccountName: account, Secret: key,
		Period: TOTPPeriod, Digits: potp.DigitsSix, Algorithm: potp.AlgorithmSHA1})
	if err != nil {
		return "", errors.WithStack(err)
	}
	return k.String(), nil
}

// TOTPCode returns the code for the given time step.
func TOTPCode(secret string, step int64) (Code, error) {
	code, err := totp.GenerateCodeCustom(normalizeTOTPSecret(secret), stepTime(step), totpOpts)
	if err != nil {
		return "", errors.WithStack(err)
	}
	return code, nil
}

// TOTPStep returns the time step for t.
func TOTPStep(t time.Time) int64 {
	return t.Unix() / TOTPPeriod
}

// VerifyTOTP checks code against the steps around now. On success it returns
// the matched step, which callers record to reject a replay of the same code.
func VerifyTOTP(secret string, code Code, now time.Time) (step int64, ok bool) {
	code = strings.TrimSpace(code)
	if len(code) != TOTPDigits {
		return 0, false
	}
	secret = normalizeTOTPSecret(secret)
	current := TOTPStep(now)
	// one step at a time (no skew in the library), to know which one matched
	for d := -totpSkew; d <= totpSkew; d++ {
		s := current + int64(d)
		if ok, err := totp.ValidateCustom(code, secret, stepTime(s), totpOpts); err == nil && ok {
			return s, true
		}
	}
	return 0, false
}

func stepTime(step int64) time.Time { return time.Unix(step*TOTPPeriod, 0) }

func normalizeTOTPSecret(secret string) string { return strings.ToUpper(strings.TrimSpace(secret)) }

func decodeTOTPSecret(secret string) ([]byte, error) {
	key, err := b32.DecodeString(normalizeTOTPSecret(secret))
	if err != nil {
		return nil, errors.Wrap(err, "totp secret")
	}
	return key, nil
}
