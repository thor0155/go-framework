package authx

import (
	"context"
	"strconv"

	"github.com/cockroachdb/errors"
	"github.com/redis/go-redis/v9"
)

// RedisVersionStore keeps token versions under "<prefix><subject>", e.g.
// "auth:tv:42" for players and "admin:tv:7" for admins. The client is looked
// up lazily because the Redis component connects during lifecycle Init.
type RedisVersionStore struct {
	client func() redis.UniversalClient
	prefix string
}

func NewRedisVersionStore(client func() redis.UniversalClient, prefix string) *RedisVersionStore {
	return &RedisVersionStore{client: client, prefix: prefix}
}

func (s *RedisVersionStore) GetVersion(ctx context.Context, subject string) (uint32, bool, error) {
	v, err := s.client().Get(ctx, s.prefix+subject).Result()
	if errors.Is(err, redis.Nil) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, errors.WithStack(err)
	}
	n, err := strconv.ParseUint(v, 10, 32)
	if err != nil {
		return 0, false, errors.WithStack(err)
	}
	return uint32(n), true, nil
}

// setMax only ever raises the stored version. Versions grow monotonically, so
// a login that read the user before a concurrent ban cannot write the older
// version back and revive the banned tokens.
var setMax = redis.NewScript(`
local cur = tonumber(redis.call("GET", KEYS[1]) or "-1")
local v = tonumber(ARGV[1])
if v > cur then redis.call("SET", KEYS[1], v) end
return 0`)

func (s *RedisVersionStore) SetVersion(ctx context.Context, subject string, version uint32) error {
	return errors.WithStack(setMax.Run(ctx, s.client(), []string{s.prefix + subject}, version).Err())
}
