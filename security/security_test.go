package security

import (
	"strings"
	"testing"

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
