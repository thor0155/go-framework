// Package onetimecode keeps one-time codes that a program sends to prove that
// someone holds an address: the code mailed to verify an email, or to reset a
// password. Only a hash of each code is stored, with a count of attempts, an
// expiry and a resend cooldown. See README.md.
package onetimecode

import (
	"context"
	"crypto/subtle"
	"time"

	"github.com/thor0155/go-framework/security"

	"github.com/cockroachdb/errors"
	"github.com/redis/go-redis/v9"
)

// ErrInvalidCode is what Check and Verify return for a wrong code, or when no
// code is left (never issued, expired, used, or its attempts used up), unless
// WithInvalidError sets another error.
var ErrInvalidCode = errors.New("onetimecode: invalid code")

// Store keeps one code per purpose and subject. A purpose names what the code
// is for ("register", "reset"); a subject is where it was sent (an email
// address). A code of one purpose never passes for another.
type Store interface {
	// TakeCooldown reports whether a code may be sent now, and if so starts
	// the cooldown. Call it before Issue, so a resend within the cooldown
	// mails nothing and the code sent last stays valid.
	TakeCooldown(ctx context.Context, purpose, subject string) (bool, error)
	// Issue makes a new code and returns it, to be sent. It replaces the
	// previous code, whose attempts no longer count.
	Issue(ctx context.Context, purpose, subject string) (string, error)
	// Check counts an attempt and reports whether code matches, leaving the
	// code in place so the caller can run further checks before Consume.
	// Past the attempts allowed the code is deleted.
	Check(ctx context.Context, purpose, subject, code string) error
	// Consume deletes the code, so it cannot be used again.
	Consume(ctx context.Context, purpose, subject string) error
	// Verify is Check, then Consume when the code matches.
	Verify(ctx context.Context, purpose, subject, code string) error
}

// NewRedisStore returns a Store in Redis. client is called for each command
// (db.RedisDB's Client). prefix starts every key, so that a Redis user
// limited to its own prefix can use it: the code is at
// <prefix>verify:<purpose>:<subject> (a hash) and the cooldown at
// <prefix>verify_cd:<purpose>:<subject>.
func NewRedisStore(client func() redis.UniversalClient, prefix string, opts ...Option) Store {
	s := &redisStore{client: client, prefix: prefix, ttl: 10 * time.Minute, cooldown: time.Minute,
		maxAttempts: 5, digits: 6, invalid: ErrInvalidCode}
	for _, o := range opts {
		o(s)
	}
	return s
}

type redisStore struct {
	client      func() redis.UniversalClient
	prefix      string
	ttl         time.Duration
	cooldown    time.Duration
	maxAttempts int64
	digits      int
	invalid     error
}

func (s *redisStore) TakeCooldown(ctx context.Context, purpose, subject string) (bool, error) {
	ok, err := s.client().SetNX(ctx, s.cooldownKey(purpose, subject), 1, s.cooldown).Result()
	if err != nil {
		return false, errors.WithStack(err)
	}
	return ok, nil
}

func (s *redisStore) Issue(ctx context.Context, purpose, subject string) (string, error) {
	code, err := security.RandomDigits(s.digits)
	if err != nil {
		return "", err
	}
	key := s.codeKey(purpose, subject)
	pipe := s.client().TxPipeline()
	// the whole hash is new: no field of the previous code is left
	pipe.Del(ctx, key)
	pipe.HSet(ctx, key, "h", digest(purpose, subject, code), "n", 0)
	pipe.Expire(ctx, key, s.ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		return "", errors.WithStack(err)
	}
	return code, nil
}

// verifyScript counts the attempt and returns the stored hash, or "" when the
// code is missing or its attempts are used up (then it is deleted).
var verifyScript = redis.NewScript(`
if redis.call("EXISTS", KEYS[1]) == 0 then return "" end
local n = redis.call("HINCRBY", KEYS[1], "n", 1)
if n > tonumber(ARGV[1]) then redis.call("DEL", KEYS[1]) return "" end
return redis.call("HGET", KEYS[1], "h")`)

func (s *redisStore) Check(ctx context.Context, purpose, subject, code string) error {
	stored, err := verifyScript.Run(ctx, s.client(), []string{s.codeKey(purpose, subject)}, s.maxAttempts).Text()
	if err != nil {
		return errors.WithStack(err)
	}
	want := digest(purpose, subject, code)
	if stored == "" || subtle.ConstantTimeCompare([]byte(stored), []byte(want)) != 1 {
		return s.invalid
	}
	return nil
}

func (s *redisStore) Consume(ctx context.Context, purpose, subject string) error {
	if err := s.client().Del(ctx, s.codeKey(purpose, subject)).Err(); err != nil {
		return errors.WithStack(err)
	}
	return nil
}

func (s *redisStore) Verify(ctx context.Context, purpose, subject, code string) error {
	if err := s.Check(ctx, purpose, subject, code); err != nil {
		return err
	}
	return s.Consume(ctx, purpose, subject)
}
