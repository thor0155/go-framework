package keygen_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thor0155/go-framework/security"
	"github.com/thor0155/go-framework/security/keygen"

	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	require.NoError(t, err)
	return string(b)
}

func TestEd25519PairIsAMatchingPair(t *testing.T) {
	dir := t.TempDir()
	g, err := keygen.NewFileGenerator(dir)
	require.NoError(t, err)
	require.NoError(t, g.ApplyEd25519Pair("jwt"))

	privBlock, _ := pem.Decode([]byte(read(t, dir, "jwt.key")))
	require.NotNil(t, privBlock)
	assert.Equal(t, "PRIVATE KEY", privBlock.Type)
	priv, err := x509.ParsePKCS8PrivateKey(privBlock.Bytes)
	require.NoError(t, err)
	pubBlock, _ := pem.Decode([]byte(read(t, dir, "jwt.pub")))
	require.NotNil(t, pubBlock)
	pub, err := x509.ParsePKIXPublicKey(pubBlock.Bytes)
	require.NoError(t, err)
	assert.True(t, priv.(ed25519.PrivateKey).Public().(ed25519.PublicKey).Equal(pub))
}

func TestRandomSecret(t *testing.T) {
	dir := t.TempDir()
	g, err := keygen.NewFileGenerator(dir)
	require.NoError(t, err)
	require.NoError(t, g.ApplyRandomSecret("aes.key", 32))

	s := read(t, dir, "aes.key")
	assert.True(t, strings.HasSuffix(s, "\n"))
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	require.NoError(t, err)
	assert.Len(t, b, 32)

	require.ErrorContains(t, g.ApplyRandomSecret("short.key", 8), "too short")
	assert.NoFileExists(t, filepath.Join(dir, "short.key"))
}

func TestTOTPSecretIsUsable(t *testing.T) {
	dir := t.TempDir()
	g, err := keygen.NewFileGenerator(dir)
	require.NoError(t, err)
	require.NoError(t, g.ApplyTOTPSecret("admin.totp"))

	secret := strings.TrimSpace(read(t, dir, "admin.totp"))
	code, err := security.TOTPCode(secret, security.TOTPStep(time.Now()))
	require.NoError(t, err)
	assert.Len(t, code, 6)
}

func TestNATSPasswordHasNoLineEnd(t *testing.T) {
	dir := t.TempDir()
	g, err := keygen.NewFileGenerator(dir)
	require.NoError(t, err)
	require.NoError(t, g.ApplyNATSPassword("nats.password"))
	assert.Regexp(t, `^[0-9a-f]{48}$`, read(t, dir, "nats.password"))
}

func TestNATSUserNKeyIsAMatchingPair(t *testing.T) {
	dir := t.TempDir()
	g, err := keygen.NewFileGenerator(dir)
	require.NoError(t, err)
	require.NoError(t, g.ApplyNATSUserNKey("nack"))

	kp, err := nkeys.FromSeed([]byte(strings.TrimSpace(read(t, dir, "nack.nkey"))))
	require.NoError(t, err)
	pub, err := kp.PublicKey()
	require.NoError(t, err)
	assert.Equal(t, pub, read(t, dir, "nack.pub"), "no line end")
	assert.True(t, nkeys.IsValidPublicUserKey(pub))
}

func TestApplyKeepsWhatIsThere(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"token", "admin.totp", "nats.password", "jwt.key", "jwt.pub", "nack.nkey", "nack.pub"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("kept"), 0o644))
	}
	var log bytes.Buffer
	g, err := keygen.NewFileGenerator(dir, keygen.WithLog(&log))
	require.NoError(t, err)

	require.NoError(t, g.ApplyRandomSecret("token", 32))
	require.NoError(t, g.ApplyTOTPSecret("admin.totp"))
	require.NoError(t, g.ApplyNATSPassword("nats.password"))
	require.NoError(t, g.ApplyEd25519Pair("jwt"))
	require.NoError(t, g.ApplyNATSUserNKey("nack"))

	for _, name := range []string{"token", "admin.totp", "nats.password", "jwt.key", "jwt.pub", "nack.nkey", "nack.pub"} {
		assert.Equal(t, "kept", read(t, dir, name), name)
	}
	assert.Empty(t, log.String(), "nothing created")
}

func TestAPairWithAFileMissingIsMadeAgain(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "jwt.key"), []byte("orphan"), 0o644))
	var log bytes.Buffer
	g, err := keygen.NewFileGenerator(dir, keygen.WithLog(&log))
	require.NoError(t, err)
	require.NoError(t, g.ApplyEd25519Pair("jwt"))

	assert.NotEqual(t, "orphan", read(t, dir, "jwt.key"), "a key without its pair is replaced")
	assert.FileExists(t, filepath.Join(dir, "jwt.pub"))
	assert.Contains(t, log.String(), "jwt.key")
	assert.Contains(t, log.String(), "jwt.pub")
}

func TestNewFileGeneratorCreatesTheDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	g, err := keygen.NewFileGenerator(dir, keygen.WithFileMode(0o600))
	require.NoError(t, err)
	require.NoError(t, g.ApplyNATSPassword("p"))
	assert.FileExists(t, filepath.Join(dir, "p"))
}
