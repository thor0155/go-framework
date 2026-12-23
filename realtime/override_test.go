package realtime

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/config"
	"github.com/thor0155/go-framework/db"
	"github.com/thor0155/go-framework/mq"
	"github.com/thor0155/go-framework/obj"
	natsbroker "github.com/thor0155/go-framework/realtime/broker/nats"
	redisbroker "github.com/thor0155/go-framework/realtime/broker/redis"
	redispresence "github.com/thor0155/go-framework/realtime/presence/redis"
	"go.uber.org/zap"
)

func TestConfigOverrideBlocks(t *testing.T) {
	helper, err := config.NewConfigHelper("testdata", "server")
	require.NoError(t, err)
	cfg, err := ProvideConfig(helper)
	require.NoError(t, err)

	// shipped inactive: the shared components are used
	assert.False(t, cfg.Broker.Nats.Active)
	assert.False(t, cfg.Broker.Redis.Active)
	assert.False(t, cfg.Presence.Redis.Active)

	// every field of the override blocks is decoded like the shared components
	assert.Equal(t, []string{"nats://nats:4222"}, cfg.Broker.Nats.URLs)
	assert.Equal(t, -1, cfg.Broker.Nats.MaxReconnects)
	assert.Equal(t, 2*time.Second, cfg.Broker.Nats.ReconnectWait)
	assert.Equal(t, 5*time.Second, cfg.Broker.Nats.DrainTimeout)
	assert.Equal(t, db.RedisModeSingle, cfg.Presence.Redis.Mode)
	assert.Equal(t, []string{"redis:6379"}, cfg.Presence.Redis.Endpoints)
	assert.Equal(t, 20, cfg.Presence.Redis.PoolSize)
	assert.Equal(t, "30s", cfg.Broker.Redis.PoolTimeout)
}

func names(objs obj.Objects) []string {
	var r []string
	for _, o := range objs {
		r = append(r, o.Name())
	}
	return r
}

func TestProvideConnections(t *testing.T) {
	logger := zap.NewNop()
	sharedNats := mq.NewNatsMQ(&mq.NatsConfig{Active: true}, logger)
	sharedRedis := db.NewRedisDB(&db.RedisConfig{Active: true}, nil, logger)

	// inactive overrides: the shared components, nothing dedicated
	cfg := testConfig()
	cfg.Broker.Driver = DriverNats
	cfg.Presence.Driver = DriverRedis
	c := ProvideConnections(cfg, sharedRedis, sharedNats, nil, logger)
	assert.Same(t, sharedNats, c.brokerNats)
	assert.Same(t, sharedRedis, c.presenceRedis)
	assert.Empty(t, c.dedicated)

	// active overrides: dedicated connections, named for the lifecycle logs
	cfg.Broker.Nats = mq.NatsConfig{Active: true, URLs: []string{"nats://127.0.0.1:1"}}
	cfg.Presence.Redis = db.RedisConfig{Active: true, Endpoints: []string{"127.0.0.1:1"}}
	cfg.Broker.Redis = db.RedisConfig{Active: true, Endpoints: []string{"127.0.0.1:1"}} // ignored: driver is nats
	c = ProvideConnections(cfg, sharedRedis, sharedNats, nil, logger)
	assert.NotSame(t, sharedNats, c.brokerNats)
	assert.Same(t, sharedRedis, c.brokerRedis)
	assert.Equal(t, []string{"realtime-broker-nats", "realtime-presence-redis"}, names(c.dedicated))

	cfg.Broker.Driver = DriverRedis
	c = ProvideConnections(cfg, sharedRedis, sharedNats, nil, logger)
	assert.Equal(t, []string{"realtime-broker-redis", "realtime-presence-redis"}, names(c.dedicated))
	assert.NotSame(t, c.brokerRedis, c.presenceRedis, "each override opens its own client")

	// the stores are built on the chosen connections
	b, err := ProvideBroker(cfg, c, logger)
	require.NoError(t, err)
	assert.IsType(t, &redisbroker.Broker{}, b)
	cfg.Broker.Driver = DriverNats
	b, err = ProvideBroker(cfg, c, logger)
	require.NoError(t, err)
	assert.IsType(t, &natsbroker.Broker{}, b)
	p, err := ProvidePresence(cfg, c, logger)
	require.NoError(t, err)
	assert.IsType(t, &redispresence.Presence{}, p)
}

// TestObjectsOrder checks what makes the lifecycle open dedicated connections
// before the hub and close them after it: they are in the objects, and their
// phase is higher than the hub's.
func TestObjectsOrder(t *testing.T) {
	logger := zap.NewNop()
	cfg := testConfig()
	cfg.Broker.Driver = DriverNats
	cfg.Broker.Nats = mq.NatsConfig{Active: true, URLs: []string{"nats://127.0.0.1:1"}}
	conns := ProvideConnections(cfg, nil, nil, nil, logger)
	b, err := ProvideBroker(cfg, conns, logger)
	require.NoError(t, err)
	p, err := ProvidePresence(cfg, conns, logger)
	require.NoError(t, err)
	hub := NewClusterHub(cfg, b, p, logger)
	srv := NewServer(cfg, newFakeTransport(), hub, nil, nil, logger)

	cfg.Presence.Driver = DriverRedis
	client, err := ProvideClient(cfg, b, p, logger)
	require.NoError(t, err)
	clientObjs := ProvideClientObjects(client, conns)
	assert.Equal(t, []string{"realtime-client", "realtime-broker-nats"}, names(obj.Objects(clientObjs)))

	objs := ProvideServerObjects(srv, hub, conns)
	require.Len(t, objs, 3)
	assert.Implements(t, (*obj.Server)(nil), objs[0])
	assert.Implements(t, (*obj.Component)(nil), objs[1])
	conn := objs[2]
	assert.Implements(t, (*obj.Component)(nil), conn)
	assert.Implements(t, (*obj.Closeable)(nil), conn)
	assert.Greater(t, conn.(obj.Phaseable).Phase(), 0, "initialised before the hub (phase 0), closed after it")
	_, hubPhased := objs[1].(obj.Phaseable)
	assert.False(t, hubPhased, "the hub runs in phase 0")
}

// newDedicatedNode builds a node whose broker and presence use dedicated
// connections, opened here the way the lifecycle does; the shared components
// are nil, proving they are not used.
func newDedicatedNode(t *testing.T, cfg *Config) (*node, *Connections) {
	t.Helper()
	conns := ProvideConnections(cfg, nil, nil, nil, zap.NewNop())
	for _, o := range conns.dedicated {
		require.NoError(t, o.(obj.Component).Init())
	}
	b, err := ProvideBroker(cfg, conns, zap.NewNop())
	require.NoError(t, err)
	p, err := ProvidePresence(cfg, conns, zap.NewNop())
	require.NoError(t, err)
	hub := NewClusterHub(cfg, b, p, zap.NewNop())
	require.NoError(t, hub.Init())
	tr := newFakeTransport()
	srv := NewServer(cfg, tr, hub, HandlerRegistrars{echoHandlers{}}, nil, zap.NewNop())
	go srv.Start()
	return &node{hub: hub, server: srv, tr: tr}, conns
}

func closeDedicated(conns *Connections) {
	for _, o := range conns.dedicated {
		_ = o.(obj.Closeable).Close(context.Background())
	}
}

func TestDedicatedConnectionsDelivery(t *testing.T) {
	natsURL := startNats(t)
	redisAddr := startRedis(t)

	cases := []struct {
		name   string
		broker func(*BrokerConfig)
	}{
		{"nats", func(c *BrokerConfig) {
			c.Driver = DriverNats
			c.Nats = mq.NatsConfig{Active: true, URLs: []string{natsURL}, MaxReconnects: -1}
		}},
		{"redis", func(c *BrokerConfig) {
			c.Driver = DriverRedis
			c.Redis = db.RedisConfig{Active: true, Endpoints: []string{redisAddr}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mk := func() *Config {
				cfg := testConfig()
				tc.broker(&cfg.Broker)
				cfg.Presence.Driver = DriverRedis
				cfg.Presence.Prefix = "dedicated-" + tc.name
				cfg.Presence.TTL = 3 * time.Second
				cfg.Presence.Redis = db.RedisConfig{Active: true, Endpoints: []string{redisAddr}}
				cfg.ApplyDefaults() // blocks replaced after testConfig need their defaults too
				return cfg
			}
			n1, c1 := newDedicatedNode(t, mk())
			n2, c2 := newDedicatedNode(t, mk())
			require.Len(t, c1.dedicated, 2)

			ca, _ := login(t, n1, "alice", true)
			cb, _ := login(t, n2, "bob", true)
			ca.primary.send(reqJoin, "lobby")
			cb.primary.send(reqJoin, "lobby")
			require.Eventually(t, func() bool {
				n, _ := n1.hub.GroupCount(context.Background(), "lobby")
				return n == 2
			}, 3*time.Second, 20*time.Millisecond)

			// redis pub/sub subscriptions are asynchronous: retry until delivered
			require.Eventually(t, func() bool {
				_ = n1.hub.PublishGroup(context.Background(), "lobby", respGroup, []byte("hi"))
				select {
				case m := <-cb.primary.in:
					return m.Type == respGroup
				case <-time.After(100 * time.Millisecond):
					return false
				}
			}, 3*time.Second, 10*time.Millisecond)

			// lifecycle order on shutdown: server, hub, then the connections
			closeNode(n1)
			closeNode(n2)
			closeDedicated(c1)
			closeDedicated(c2)
		})
	}
}
