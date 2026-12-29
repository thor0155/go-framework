package onetimecode

import "time"

// Option configures NewRedisStore.
type Option func(*redisStore)

// WithTTL sets how long a code is valid after Issue (10 minutes by default).
func WithTTL(d time.Duration) Option {
	return func(s *redisStore) { s.ttl = d }
}

// WithCooldown sets how long TakeCooldown refuses another send (1 minute by
// default).
func WithCooldown(d time.Duration) Option {
	return func(s *redisStore) { s.cooldown = d }
}

// WithMaxAttempts sets how many checks a code allows, right or wrong, before
// it is deleted (5 by default).
func WithMaxAttempts(n int64) Option {
	return func(s *redisStore) { s.maxAttempts = n }
}

// WithDigits sets the length of a code (6 by default).
func WithDigits(n int) Option {
	return func(s *redisStore) { s.digits = n }
}

// WithInvalidError sets the error Check and Verify return for a code that
// does not pass, such as a program's own API error (ErrInvalidCode by
// default).
func WithInvalidError(err error) Option {
	return func(s *redisStore) { s.invalid = err }
}
