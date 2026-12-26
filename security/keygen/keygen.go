// Package keygen creates secrets as files of a directory: key pairs, random
// keys and tokens, TOTP secrets, NATS passwords and NKEYs. Each Apply method
// creates its file only when it is not there yet, so a program can apply the
// whole set it needs every time it starts, and a file that exists, perhaps a
// key that encrypts data already, is never replaced. See README.md.
package keygen

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/thor0155/go-framework/security"

	"github.com/cockroachdb/errors"
	"github.com/nats-io/nkeys"
)

// Generator creates secrets, each only when it is not there yet. A name is
// a file name in the generator's directory (or the stem of two, for a key
// pair).
type Generator interface {
	// ApplyEd25519Pair creates an Ed25519 key pair: name.key, the private
	// key (PKCS #8, PEM), and name.pub, the public key (PKIX, PEM). Either
	// file missing makes both again.
	ApplyEd25519Pair(name string) error
	// ApplyRandomSecret creates size random bytes, base64-encoded with a
	// line end: an AES key, a token shared by services. size is at least 16.
	ApplyRandomSecret(name string, size int) error
	// ApplyTOTPSecret creates a TOTP secret, base32 as an authenticator app
	// takes it, with a line end.
	ApplyTOTPSecret(name string) error
	// ApplyNATSPassword creates a NATS password: 24 random bytes as hex,
	// without a line end, since a server or a service reads it from an
	// environment variable whole.
	ApplyNATSPassword(name string) error
	// ApplyNATSUserNKey creates a NATS user NKEY: name.nkey, the seed the
	// client signs in with, and name.pub, the public key the server knows
	// the user by (without a line end, for an environment variable). Either
	// file missing makes both again.
	ApplyNATSUserNKey(name string) error
}

// Option configures NewFileGenerator.
type Option func(*fileGenerator)

// WithLog names on w each file the generator creates (nothing by default).
func WithLog(w io.Writer) Option {
	return func(g *fileGenerator) { g.log = w }
}

// WithFileMode sets the mode of the files it creates. The default, 0644,
// lets a container's non-root user read files mounted from the host; 0600
// keeps them to their owner.
func WithFileMode(mode os.FileMode) Option {
	return func(g *fileGenerator) { g.mode = mode }
}

// NewFileGenerator returns a Generator that writes into dir, which it
// creates when missing (0755, so that a container's user can enter it).
func NewFileGenerator(dir string, opts ...Option) (Generator, error) {
	g := &fileGenerator{dir: dir, log: io.Discard, mode: 0o644}
	for _, o := range opts {
		o(g)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, errors.WithStack(err)
	}
	return g, nil
}

type fileGenerator struct {
	dir  string
	log  io.Writer
	mode os.FileMode
}

func (g *fileGenerator) ApplyEd25519Pair(name string) error {
	priv, pub := g.path(name+".key"), g.path(name+".pub")
	if exists(priv) && exists(pub) {
		return nil
	}
	pk, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return errors.WithStack(err)
	}
	skDER, err := x509.MarshalPKCS8PrivateKey(sk)
	if err != nil {
		return errors.WithStack(err)
	}
	pkDER, err := x509.MarshalPKIXPublicKey(pk)
	if err != nil {
		return errors.WithStack(err)
	}
	if err := g.write(priv, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: skDER})); err != nil {
		return err
	}
	return g.write(pub, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pkDER}))
}

func (g *fileGenerator) ApplyRandomSecret(name string, size int) error {
	if size < 16 {
		return errors.Newf("keygen: %s: a random secret of %d bytes is too short (16 at least)", name, size)
	}
	path := g.path(name)
	if exists(path) {
		return nil
	}
	b, err := security.RandomBytes(size)
	if err != nil {
		return err
	}
	return g.write(path, []byte(base64.StdEncoding.EncodeToString(b)+"\n"))
}

func (g *fileGenerator) ApplyTOTPSecret(name string) error {
	path := g.path(name)
	if exists(path) {
		return nil
	}
	s, err := security.NewTOTPSecret()
	if err != nil {
		return err
	}
	return g.write(path, []byte(s+"\n"))
}

func (g *fileGenerator) ApplyNATSPassword(name string) error {
	path := g.path(name)
	if exists(path) {
		return nil
	}
	b, err := security.RandomBytes(24)
	if err != nil {
		return err
	}
	return g.write(path, []byte(hex.EncodeToString(b)))
}

func (g *fileGenerator) ApplyNATSUserNKey(name string) error {
	seedPath, pubPath := g.path(name+".nkey"), g.path(name+".pub")
	if exists(seedPath) && exists(pubPath) {
		return nil
	}
	kp, err := nkeys.CreateUser()
	if err != nil {
		return errors.WithStack(err)
	}
	seed, err := kp.Seed()
	if err != nil {
		return errors.WithStack(err)
	}
	pub, err := kp.PublicKey()
	if err != nil {
		return errors.WithStack(err)
	}
	if err := g.write(seedPath, append(seed, '\n')); err != nil {
		return err
	}
	return g.write(pubPath, []byte(pub))
}

func (g *fileGenerator) path(name string) string { return filepath.Join(g.dir, name) }

func (g *fileGenerator) write(path string, data []byte) error {
	if err := os.WriteFile(path, data, g.mode); err != nil {
		return errors.WithStack(err)
	}
	_, _ = fmt.Fprintln(g.log, "created", path)
	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
