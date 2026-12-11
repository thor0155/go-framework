// Package authx issues and verifies access tokens: Ed25519-signed JWTs with
// a token version claim. The issuing service holds the private key; every
// other service verifies with the public key alone. Bumping a subject's
// version in the TokenVersionStore revokes all of its outstanding tokens.
// A Verifier accepts exactly one audience, so tokens of different kinds of
// subject (e.g. users and admins) cannot be swapped.
package authx

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"os"
	"strconv"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/golang-jwt/jwt/v5"
	"github.com/thor0155/go-framework/errorx"
	"github.com/thor0155/go-framework/security"
)

type Claims struct {
	jwt.RegisteredClaims
	// TokenVersion must equal the subject's current version in the
	// TokenVersionStore; bumping it revokes every outstanding token at once.
	TokenVersion uint32 `json:"tv"`
}

// SubjectID parses the subject as a numeric user/admin id.
func (c *Claims) SubjectID() (uint64, error) {
	return strconv.ParseUint(c.Subject, 10, 64)
}

// TokenVersionStore keeps the current token version of each subject.
// SetVersion must never lower a stored version.
type TokenVersionStore interface {
	GetVersion(ctx context.Context, subject string) (uint32, bool, error)
	SetVersion(ctx context.Context, subject string, version uint32) error
}

// ------------------------------------------------------------------ issuer

type Issuer struct {
	key      ed25519.PrivateKey
	issuer   string
	audience string
	ttl      time.Duration
	now      func() time.Time
}

func NewIssuer(key ed25519.PrivateKey, issuer, audience string, ttl time.Duration) *Issuer {
	return &Issuer{key: key, issuer: issuer, audience: audience, ttl: ttl, now: time.Now}
}

// Issue signs an access token for subject at the given token version.
func (i *Issuer) Issue(subject string, version uint32) (token string, expiresAt time.Time, err error) {
	jti, err := security.RandomToken(16)
	if err != nil {
		return "", time.Time{}, err
	}
	now := i.now()
	expiresAt = now.Add(i.ttl)
	claims := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    i.issuer,
			Subject:   subject,
			Audience:  jwt.ClaimStrings{i.audience},
			ID:        jti,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
		TokenVersion: version,
	}
	token, err = jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(i.key)
	return token, expiresAt, errors.WithStack(err)
}

func (i *Issuer) TTL() time.Duration { return i.ttl }

// ------------------------------------------------------------------ verifier

type Verifier struct {
	key      ed25519.PublicKey
	issuer   string
	audience string
	versions TokenVersionStore
	now      func() time.Time
}

func NewVerifier(key ed25519.PublicKey, issuer, audience string, versions TokenVersionStore) *Verifier {
	return &Verifier{key: key, issuer: issuer, audience: audience, versions: versions, now: time.Now}
}

// Verify checks signature, issuer, audience, expiry and token version.
// It returns errorx.TokenExpiredError or errorx.InvalidTokenError on failure.
func (v *Verifier) Verify(ctx context.Context, raw string) (*Claims, error) {
	claims := &Claims{}
	_, err := jwt.ParseWithClaims(raw, claims,
		func(*jwt.Token) (any, error) { return v.key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithIssuer(v.issuer),
		jwt.WithAudience(v.audience),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(v.now),
	)
	switch {
	case errors.Is(err, jwt.ErrTokenExpired):
		return nil, errorx.TokenExpiredError
	case err != nil:
		return nil, errorx.InvalidTokenError
	}

	// Fail closed: a missing version (e.g. Redis was flushed) means re-login.
	current, found, err := v.versions.GetVersion(ctx, claims.Subject)
	if err != nil {
		return nil, err
	}
	if !found || current != claims.TokenVersion {
		return nil, errorx.InvalidTokenError
	}
	return claims, nil
}

// ------------------------------------------------------------------ keys

// LoadPrivateKey reads a PKCS#8 PEM Ed25519 private key.
func LoadPrivateKey(path string) (ed25519.PrivateKey, error) {
	block, err := readPEM(path)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.Wrapf(err, "parse private key %q", path)
	}
	ed, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.Newf("%q is not an Ed25519 private key", path)
	}
	return ed, nil
}

// LoadPublicKey reads a PKIX PEM Ed25519 public key.
func LoadPublicKey(path string) (ed25519.PublicKey, error) {
	block, err := readPEM(path)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, errors.Wrapf(err, "parse public key %q", path)
	}
	ed, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, errors.Newf("%q is not an Ed25519 public key", path)
	}
	return ed, nil
}

func readPEM(path string) (*pem.Block, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.Wrapf(err, "read key %q", path)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.Newf("%q contains no PEM block", path)
	}
	return block, nil
}
