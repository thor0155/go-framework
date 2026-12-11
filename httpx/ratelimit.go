package httpx

import (
	"context"
	"fmt"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/redis/go-redis/v9"
	"github.com/thor0155/go-framework/errorx"
)

// RateLimiter is a fixed-window counter in Redis.
type RateLimiter struct {
	client func() redis.UniversalClient
	prefix string
}

func NewRateLimiter(client func() redis.UniversalClient, prefix string) *RateLimiter {
	return &RateLimiter{client: client, prefix: prefix}
}

type Limit struct {
	Max    int64
	Window time.Duration
}

var rateScript = redis.NewScript(`
local n = redis.call("INCR", KEYS[1])
if n == 1 then redis.call("PEXPIRE", KEYS[1], ARGV[1]) end
return n`)

// Allow counts one hit for (scope, key) and returns TooManyRequestsError once
// the window's limit is exceeded.
func (r *RateLimiter) Allow(ctx context.Context, scope, key string, l Limit) error {
	window := time.Now().UnixMilli() / l.Window.Milliseconds()
	k := fmt.Sprintf("%s%s:%s:%d", r.prefix, scope, key, window)
	n, err := rateScript.Run(ctx, r.client(), []string{k}, l.Window.Milliseconds()).Int64()
	if err != nil {
		return errors.WithStack(err)
	}
	if n > l.Max {
		return errorx.TooManyRequestsError
	}
	return nil
}
