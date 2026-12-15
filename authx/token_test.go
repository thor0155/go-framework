package authx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/errorx"
)

type memStore map[string]uint32

func (m memStore) GetVersion(_ context.Context, s string) (uint32, bool, error) {
	v, ok := m[s]
	return v, ok, nil
}
func (m memStore) SetVersion(_ context.Context, s string, v uint32) error { m[s] = v; return nil }

func newPair(t *testing.T, store TokenVersionStore, aud string) (*Issuer, *Verifier) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return NewIssuer(priv, "test-iss", aud, time.Minute), NewVerifier(pub, "test-iss", aud, store)
}

func TestIssueAndVerify(t *testing.T) {
	store := memStore{"42": 3}
	iss, ver := newPair(t, store, "player")
	tok, exp, err := iss.Issue("42", 3)
	require.NoError(t, err)
	assert.True(t, exp.After(time.Now()), "the expiry is ahead")
	c, err := ver.Verify(context.Background(), tok)
	require.NoError(t, err)
	id, err := c.SubjectID()
	require.NoError(t, err)
	assert.EqualValues(t, 42, id)
	assert.EqualValues(t, 3, c.TokenVersion)
}

func TestVerifyRejects(t *testing.T) {
	ctx := context.Background()
	store := memStore{"42": 3}
	iss, ver := newPair(t, store, "player")

	// token version bumped (ban / password reset)
	tok, _, _ := iss.Issue("42", 3)
	store["42"] = 4
	_, err := ver.Verify(ctx, tok)
	assert.Equal(t, errorx.ErrorCodeInvalidToken, errorx.GetCode(err), "bumped version")
	// version missing from the store: fail closed
	delete(store, "42")
	_, err = ver.Verify(ctx, tok)
	assert.Equal(t, errorx.ErrorCodeInvalidToken, errorx.GetCode(err), "missing version")
	store["42"] = 3

	// expired
	iss.now = func() time.Time { return time.Now().Add(-2 * time.Minute) }
	old, _, _ := iss.Issue("42", 3)
	iss.now = time.Now
	_, err = ver.Verify(ctx, old)
	assert.Equal(t, errorx.ErrorCodeTokenExpired, errorx.GetCode(err), "expired")

	// admin token presented to a player verifier
	adminIss, _ := newPair(t, store, "admin")
	adminIss.key = iss.key // same key, different audience
	adminTok, _, _ := adminIss.Issue("42", 3)
	_, err = ver.Verify(ctx, adminTok)
	assert.Equal(t, errorx.ErrorCodeInvalidToken, errorx.GetCode(err), "wrong audience")

	// signed by another key
	otherIss, _ := newPair(t, store, "player")
	forged, _, _ := otherIss.Issue("42", 3)
	_, err = ver.Verify(ctx, forged)
	assert.Equal(t, errorx.ErrorCodeInvalidToken, errorx.GetCode(err), "foreign key")

	// garbage and alg=none
	for _, bad := range []string{"", "abc.def.ghi", "eyJhbGciOiJub25lIn0.eyJzdWIiOiI0MiJ9."} {
		_, err := ver.Verify(ctx, bad)
		assert.Equal(t, errorx.ErrorCodeInvalidToken, errorx.GetCode(err), "garbage %q", bad)
	}
}
