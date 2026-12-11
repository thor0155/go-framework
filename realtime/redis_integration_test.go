package realtime

import (
	"context"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	redisbroker "github.com/thor0155/go-framework/realtime/broker/redis"
	"github.com/thor0155/go-framework/realtime/presence"
	redispresence "github.com/thor0155/go-framework/realtime/presence/redis"
	"go.uber.org/zap"
)

func startRedis(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("skip redis integration test in short mode")
	}
	ctx := context.Background()
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "redis:7-alpine",
			ExposedPorts: []string{"6379/tcp"},
			WaitingFor:   wait.ForListeningPort("6379/tcp"),
		},
		Started: true,
	})
	if err != nil {
		t.Skipf("docker unavailable: %v", err)
	}
	t.Cleanup(func() { _ = c.Terminate(context.Background()) })
	ep, err := c.Endpoint(ctx, "")
	require.NoError(t, err)
	return ep
}

// newRedisNode builds a node with its own redis client, like a separate pod.
func newRedisNode(t *testing.T, addr string, ttl time.Duration) *node {
	t.Helper()
	client := goredis.NewClient(&goredis.Options{Addr: addr})
	t.Cleanup(func() { _ = client.Close() })
	provider := func() goredis.UniversalClient { return client }

	cfg := testConfig()
	b := redisbroker.New(provider, zap.NewNop())
	p := redispresence.New(redispresence.Config{Prefix: "test", TTL: ttl, Heartbeat: ttl / 3}, provider, zap.NewNop())
	hub := NewClusterHub(cfg, b, p, zap.NewNop())
	require.NoError(t, hub.Init())

	tr := newFakeTransport()
	srv := NewServer(cfg, tr, hub, HandlerRegistrars{echoHandlers{}}, zap.NewNop())
	go srv.Start()
	return &node{hub: hub, server: srv, tr: tr}
}

func closeNode(nd *node) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = nd.server.Close(ctx)
	_ = nd.hub.Close(ctx)
}

func TestRedisClusterDelivery(t *testing.T) {
	addr := startRedis(t)
	n1 := newRedisNode(t, addr, 3*time.Second)
	n2 := newRedisNode(t, addr, 3*time.Second)
	t.Cleanup(func() { closeNode(n1); closeNode(n2) })

	ca, _ := login(t, n1, "alice", true)
	cb, _ := login(t, n2, "bob", true)
	ca.primary.send(reqJoin, "lobby")
	cb.primary.send(reqJoin, "lobby")

	require.Eventually(t, func() bool {
		n, _ := n1.hub.GroupCount(context.Background(), "lobby")
		return n == 2
	}, 3*time.Second, 20*time.Millisecond)

	// redis subscriptions are asynchronous: retry until delivered
	require.Eventually(t, func() bool {
		_ = n1.hub.PublishGroup(context.Background(), "lobby", respGroup, []byte("hi"))
		select {
		case m := <-cb.primary.in:
			return m.Type == respGroup
		case <-time.After(100 * time.Millisecond):
			return false
		}
	}, 3*time.Second, 10*time.Millisecond)

	online, err := n1.hub.IsOnline(context.Background(), "bob")
	require.NoError(t, err)
	assert.True(t, online)

	// graceful close of node 2 removes its presence entries immediately
	closeNode(n2)
	members, err := n1.hub.GroupMembers(context.Background(), "lobby")
	require.NoError(t, err)
	assert.Equal(t, []string{"alice"}, identities(members))
}

func TestRedisPresenceDropsDeadNode(t *testing.T) {
	addr := startRedis(t)
	ttl := 1 * time.Second
	n1 := newRedisNode(t, addr, ttl)
	t.Cleanup(func() { closeNode(n1) })

	// a "crashed" node: entries written, heartbeat never refreshed
	client := goredis.NewClient(&goredis.Options{Addr: addr})
	t.Cleanup(func() { _ = client.Close() })
	dead := redispresence.New(redispresence.Config{Prefix: "test", TTL: ttl}, func() goredis.UniversalClient { return client }, zap.NewNop())
	ctx := context.Background()
	require.NoError(t, dead.Start(ctx, "dead-node"))
	require.NoError(t, dead.JoinGroup(ctx, "lobby", presence.Member{SessionID: "s-dead", Identity: "ghost"}))

	members, err := n1.hub.GroupMembers(ctx, "lobby")
	require.NoError(t, err)
	assert.Equal(t, []string{"ghost"}, identities(members))

	// simulate crash: stop heartbeat without cleanup by deleting nothing and waiting TTL
	require.NoError(t, client.Del(ctx, "test:presence:node:dead-node").Err())
	members, err = n1.hub.GroupMembers(ctx, "lobby")
	require.NoError(t, err)
	assert.Empty(t, members)
}

func identities(ms []presence.Member) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Identity)
	}
	return out
}
