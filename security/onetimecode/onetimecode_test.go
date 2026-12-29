package onetimecode

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/thor0155/go-framework/testenv"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var redisEnv testenv.Redis

func TestMain(m *testing.M) {
	code := m.Run()
	redisEnv.Stop()
	os.Exit(code)
}

const subject = "ann@example.com"

func newStore(t *testing.T, opts ...Option) (Store, redis.UniversalClient) {
	c := redisEnv.Client(t)
	require.NoError(t, c.FlushAll(context.Background()).Err())
	return NewRedisStore(func() redis.UniversalClient { return c }, "app:", opts...), c
}

func issue(t *testing.T, s Store, purpose string) string {
	code, err := s.Issue(context.Background(), purpose, subject)
	require.NoError(t, err)
	return code
}

// a code that differs from code
func wrong(code string) string {
	if code[0] == '0' {
		return "1" + code[1:]
	}
	return "0" + code[1:]
}

func TestVerifyOnce(t *testing.T) {
	ctx := context.Background()
	s, c := newStore(t)
	code := issue(t, s, "register")
	assert.Len(t, code, 6)

	// only the hash is stored, under the prefix, with the expiry
	h, err := c.HGetAll(ctx, "app:verify:register:"+subject).Result()
	require.NoError(t, err)
	assert.NotContains(t, h["h"], code)
	assert.Equal(t, "0", h["n"])
	ttl, err := c.TTL(ctx, "app:verify:register:"+subject).Result()
	require.NoError(t, err)
	assert.InDelta(t, (10 * time.Minute).Seconds(), ttl.Seconds(), 5)

	require.NoError(t, s.Verify(ctx, "register", subject, code))
	assert.ErrorIs(t, s.Verify(ctx, "register", subject, code), ErrInvalidCode, "used already")
}

func TestCheckLeavesTheCode(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	code := issue(t, s, "register")
	require.NoError(t, s.Check(ctx, "register", subject, code))
	require.NoError(t, s.Check(ctx, "register", subject, code), "still there after Check")
	require.NoError(t, s.Consume(ctx, "register", subject))
	assert.ErrorIs(t, s.Check(ctx, "register", subject, code), ErrInvalidCode, "consumed")
}

// A code passes neither for another purpose nor another subject.
func TestBoundToPurposeAndSubject(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	code := issue(t, s, "register")
	assert.ErrorIs(t, s.Check(ctx, "reset", subject, code), ErrInvalidCode)
	assert.ErrorIs(t, s.Check(ctx, "register", "bob@example.com", code), ErrInvalidCode)
	assert.NoError(t, s.Check(ctx, "register", subject, code))
}

// Every check counts, right or wrong; past the limit the code is gone, the
// right one included.
func TestAttemptsUsedUp(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t, WithMaxAttempts(3))
	code := issue(t, s, "register")
	for i := 0; i < 3; i++ {
		assert.ErrorIs(t, s.Check(ctx, "register", subject, wrong(code)), ErrInvalidCode)
	}
	assert.ErrorIs(t, s.Check(ctx, "register", subject, code), ErrInvalidCode, "the fourth attempt")
}

// A new code replaces the old one, and its attempts start again.
func TestIssueReplaces(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t, WithMaxAttempts(2))
	old := issue(t, s, "register")
	assert.ErrorIs(t, s.Check(ctx, "register", subject, wrong(old)), ErrInvalidCode)
	assert.ErrorIs(t, s.Check(ctx, "register", subject, wrong(old)), ErrInvalidCode)
	code := issue(t, s, "register")
	if code != old {
		assert.ErrorIs(t, s.Check(ctx, "register", subject, old), ErrInvalidCode, "the old code")
	}
	assert.NoError(t, s.Check(ctx, "register", subject, code), "the new code, attempts counted again")
}

func TestExpires(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t, WithTTL(time.Second))
	code := issue(t, s, "reset")
	time.Sleep(1500 * time.Millisecond)
	assert.ErrorIs(t, s.Check(ctx, "reset", subject, code), ErrInvalidCode)
}

func TestCooldown(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t, WithCooldown(time.Second))
	ok, err := s.TakeCooldown(ctx, "register", subject)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = s.TakeCooldown(ctx, "register", subject)
	require.NoError(t, err)
	assert.False(t, ok, "within the cooldown")
	ok, err = s.TakeCooldown(ctx, "reset", subject)
	require.NoError(t, err)
	assert.True(t, ok, "another purpose")
	time.Sleep(1500 * time.Millisecond)
	ok, err = s.TakeCooldown(ctx, "register", subject)
	require.NoError(t, err)
	assert.True(t, ok, "after the cooldown")
}

func TestOptions(t *testing.T) {
	ctx := context.Background()
	mine := errors.New("mine")
	s, _ := newStore(t, WithDigits(8), WithInvalidError(mine))
	code := issue(t, s, "register")
	assert.Len(t, code, 8)
	assert.ErrorIs(t, s.Check(ctx, "register", subject, wrong(code)), mine)
}
