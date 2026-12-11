package authx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"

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
	if err != nil {
		t.Fatal(err)
	}
	return NewIssuer(priv, "test-iss", aud, time.Minute), NewVerifier(pub, "test-iss", aud, store)
}

func TestIssueAndVerify(t *testing.T) {
	store := memStore{"42": 3}
	iss, ver := newPair(t, store, "player")
	tok, exp, err := iss.Issue("42", 3)
	if err != nil {
		t.Fatal(err)
	}
	if time.Until(exp) <= 0 {
		t.Fatal("expiry in the past")
	}
	c, err := ver.Verify(context.Background(), tok)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if id, _ := c.SubjectID(); id != 42 || c.TokenVersion != 3 {
		t.Fatalf("claims: %+v", c)
	}
}

func TestVerifyRejects(t *testing.T) {
	ctx := context.Background()
	store := memStore{"42": 3}
	iss, ver := newPair(t, store, "player")

	// token version bumped (ban / password reset)
	tok, _, _ := iss.Issue("42", 3)
	store["42"] = 4
	if _, err := ver.Verify(ctx, tok); errorx.GetCode(err) != errorx.ErrorCodeInvalidToken {
		t.Errorf("bumped version: %v", err)
	}
	// version missing from the store: fail closed
	delete(store, "42")
	if _, err := ver.Verify(ctx, tok); errorx.GetCode(err) != errorx.ErrorCodeInvalidToken {
		t.Errorf("missing version: %v", err)
	}
	store["42"] = 3

	// expired
	iss.now = func() time.Time { return time.Now().Add(-2 * time.Minute) }
	old, _, _ := iss.Issue("42", 3)
	iss.now = time.Now
	if _, err := ver.Verify(ctx, old); errorx.GetCode(err) != errorx.ErrorCodeTokenExpired {
		t.Errorf("expired: %v", err)
	}

	// admin token presented to a player verifier
	adminIss, _ := newPair(t, store, "admin")
	adminIss.key = iss.key // same key, different audience
	adminTok, _, _ := adminIss.Issue("42", 3)
	if _, err := ver.Verify(ctx, adminTok); errorx.GetCode(err) != errorx.ErrorCodeInvalidToken {
		t.Errorf("wrong audience: %v", err)
	}

	// signed by another key
	otherIss, _ := newPair(t, store, "player")
	forged, _, _ := otherIss.Issue("42", 3)
	if _, err := ver.Verify(ctx, forged); errorx.GetCode(err) != errorx.ErrorCodeInvalidToken {
		t.Errorf("foreign key: %v", err)
	}

	// garbage and alg=none
	for _, bad := range []string{"", "abc.def.ghi", "eyJhbGciOiJub25lIn0.eyJzdWIiOiI0MiJ9."} {
		if _, err := ver.Verify(ctx, bad); errorx.GetCode(err) != errorx.ErrorCodeInvalidToken {
			t.Errorf("garbage %q: %v", bad, err)
		}
	}
}
