package httpx

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/thor0155/go-framework/errorx"
)

// RateLimiter is a fixed-window counter in Redis.
type RateLimiter struct {
	client func() redis.UniversalClient
	prefix string
	scale  int64
}

func NewRateLimiter(client func() redis.UniversalClient, prefix string) *RateLimiter {
	return &RateLimiter{client: client, prefix: prefix, scale: 1}
}

// Scaled returns a limiter that multiplies every Limit.Max by n, e.g. to relax
// production limits in local runs and tests. n < 1 counts as 1. It shares the
// counters of r.
func (r *RateLimiter) Scaled(n int64) *RateLimiter {
	s := *r
	s.scale = max(n, 1)
	return &s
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
// the window's limit (times the scale) is exceeded.
func (r *RateLimiter) Allow(ctx context.Context, scope, key string, l Limit) error {
	window := time.Now().UnixMilli() / l.Window.Milliseconds()
	k := fmt.Sprintf("%s%s:%s:%d", r.prefix, scope, key, window)
	n, err := rateScript.Run(ctx, r.client(), []string{k}, l.Window.Milliseconds()).Int64()
	if err != nil {
		return errors.WithStack(err)
	}
	if n > l.Max*r.scale {
		return errorx.TooManyRequestsError
	}
	return nil
}

// ByIP is a middleware that limits requests per client IP (gin's ClientIP,
// so configure trusted proxies).
func (r *RateLimiter) ByIP(scope string, l Limit) gin.HandlerFunc {
	return r.middleware(scope, l, func(c *gin.Context) (string, error) { return c.ClientIP(), nil })
}

// BySubject is a middleware that limits requests per authenticated subject.
// It must run after RequireAuth (or a middleware calling SetClaims); without
// claims the request is refused as Unauthorized.
func (r *RateLimiter) BySubject(scope string, l Limit) gin.HandlerFunc {
	return r.middleware(scope, l, func(c *gin.Context) (string, error) {
		id, err := SubjectID(c)
		return strconv.FormatUint(id, 10), err
	})
}

func (r *RateLimiter) middleware(scope string, l Limit, key func(*gin.Context) (string, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		k, err := key(c)
		if err == nil {
			err = r.Allow(c.Request.Context(), scope, k, l)
		}
		if err != nil {
			Error(c, err)
			return
		}
		c.Next()
	}
}
