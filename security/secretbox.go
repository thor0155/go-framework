package security

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"os"
	"strings"

	"github.com/cockroachdb/errors"
)

// SecretBox encrypts small secrets (such as TOTP seeds) at rest with
// AES-256-GCM. Output layout: nonce || ciphertext+tag.
type SecretBox struct {
	aead cipher.AEAD
}

func NewSecretBox(key []byte) (*SecretBox, error) {
	if len(key) != 32 {
		return nil, errors.Newf("secret box key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &SecretBox{aead: aead}, nil
}

// NewSecretBoxFromFile reads a base64-encoded 32-byte key from a file.
func NewSecretBoxFromFile(path string) (*SecretBox, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.Wrapf(err, "read secret box key %q", path)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		return nil, errors.Wrap(err, "decode secret box key")
	}
	return NewSecretBox(key)
}

func (b *SecretBox) Seal(plaintext []byte) ([]byte, error) {
	nonce, err := RandomBytes(b.aead.NonceSize())
	if err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, plaintext, nil), nil
}

func (b *SecretBox) Open(sealed []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("sealed data too short")
	}
	out, err := b.aead.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return nil, errors.Wrap(err, "open sealed data")
	}
	return out, nil
}
