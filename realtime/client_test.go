package realtime

import (
	"context"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	localbroker "github.com/thor0155/go-framework/realtime/broker/local"
	redisbroker "github.com/thor0155/go-framework/realtime/broker/redis"
	localpresence "github.com/thor0155/go-framework/realtime/presence/local"
	redispresence "github.com/thor0155/go-framework/realtime/presence/redis"
	"go.uber.org/zap"
)

// the hub of a realtime node is also a Client
var (
	_ Client    = (*ClusterHub)(nil)
	_ Messenger = (*ClusterClient)(nil)
	_ Directory = (*ClusterClient)(nil)
)

func TestProvideClientRejectsLocalDrivers(t *testing.T) {
	cfg := testConfig() // local broker and presence by default
	_, err := ProvideClient(cfg, localbroker.New(), localpresence.New(), zap.NewNop())
	assert.ErrorIs(t, err, ErrClusterDriverRequired)

	cfg.Broker.Driver = DriverNats
	_, err = ProvideClient(cfg, localbroker.New(), localpresence.New(), zap.NewNop())
	assert.ErrorIs(t, err, ErrClusterDriverRequired, "presence is still local")

	cfg.Presence.Driver = DriverRedis
	c, err := ProvideClient(cfg, localbroker.New(), localpresence.New(), zap.NewNop())
	require.NoError(t, err)
	assert.Equal(t, "realtime-client", c.Name())
}

// TestClientDelivery: a client in another process (sharing only the broker
// and presence) reaches sessions hosted by a realtime node.
func TestClientDelivery(t *testing.T) {
	b, p := localbroker.New(), localpresence.New()
	cfg := testConfig()
	hub := NewClusterHub(cfg, b, p, zap.NewNop())
	require.NoError(t, hub.Init())
	tr := newFakeTransport()
	srv := NewServer(cfg, tr, hub, HandlerRegistrars{echoHandlers{}}, nil, zap.NewNop())
	go srv.Start()
	nd := &node{hub: hub, server: srv, tr: tr}
	t.Cleanup(func() { closeNode(nd) })

	client := NewClusterClient(cfg, b, p, zap.NewNop())
	require.NoError(t, client.Init())
	ctx := context.Background()

	ca, sid := login(t, nd, "alice", true)
	ca.primary.send(reqJoin, "lobby")
	require.Eventually(t, func() bool {
		n, _ := client.GroupCount(ctx, "lobby")
		return n == 1
	}, 2*time.Second, 10*time.Millisecond)

	online, err := client.IsOnline(ctx, "alice")
	require.NoError(t, err)
	assert.True(t, online)
	members, err := client.UserSessions(ctx, "alice")
	require.NoError(t, err)
	require.Len(t, members, 1)
	assert.Equal(t, sid, members[0].SessionID)

	require.NoError(t, client.SendToUser(ctx, "alice", respNotify, []byte("to-user")))
	assert.Equal(t, "to-user", string(ca.primary.recv(t).Payload))
	require.NoError(t, client.SendToSession(ctx, sid, respNotify, []byte("to-session")))
	assert.Equal(t, "to-session", string(ca.primary.recv(t).Payload))
	require.NoError(t, client.PublishGroup(ctx, "lobby", respGroup, []byte("to-group")))
	assert.Equal(t, "to-group", string(ca.primary.recv(t).Payload))
	require.NoError(t, client.BroadcastAll(ctx, respNotify, []byte("to-all")))
	assert.Equal(t, "to-all", string(ca.primary.recv(t).Payload))

	require.NoError(t, client.Kick(ctx, sid, "admin"))
	select {
	case <-ca.conn.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("not kicked")
	}
}

// TestClientRedisReadOnly: a client opens presence read-only, so the admin
// process never shows up as a realtime node, and closing it leaves the
// node's entries alone.
func TestClientRedisReadOnly(t *testing.T) {
	addr := startRedis(t)
	nd := newRedisNode(t, addr, 3*time.Second)
	t.Cleanup(func() { closeNode(nd) })

	rc := goredis.NewClient(&goredis.Options{Addr: addr})
	t.Cleanup(func() { _ = rc.Close() })
	provider := func() goredis.UniversalClient { return rc }
	cfg := testConfig()
	client := NewClusterClient(cfg,
		redisbroker.New(provider, zap.NewNop()),
		redispresence.New(redispresence.Config{Prefix: "test", TTL: 3 * time.Second}, provider, zap.NewNop()),
		zap.NewNop())
	require.NoError(t, client.Init())
	ctx := context.Background()

	nodeKeys := func() []string {
		keys, err := rc.Keys(ctx, "test:presence:node:*").Result()
		require.NoError(t, err)
		return keys
	}
	assert.Len(t, nodeKeys(), 1, "only the realtime node is registered")

	ca, _ := login(t, nd, "alice", true)
	online, err := client.IsOnline(ctx, "alice")
	require.NoError(t, err)
	assert.True(t, online)

	// redis pub/sub subscriptions are asynchronous: retry until delivered
	require.Eventually(t, func() bool {
		_ = client.SendToUser(ctx, "alice", respNotify, []byte("from-admin"))
		select {
		case m := <-ca.primary.in:
			return string(m.Payload) == "from-admin"
		case <-time.After(100 * time.Millisecond):
			return false
		}
	}, 3*time.Second, 10*time.Millisecond)

	require.NoError(t, client.Close(ctx))
	assert.Len(t, nodeKeys(), 1, "closing the client removes nothing")
	online, err = nd.hub.IsOnline(ctx, "alice")
	require.NoError(t, err)
	assert.True(t, online)
}
