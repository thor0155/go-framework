package realtime

import (
	"context"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/thor0155/go-framework/mq"
	natsbroker "github.com/thor0155/go-framework/realtime/broker/nats"
	redispresence "github.com/thor0155/go-framework/realtime/presence/redis"
	"go.uber.org/zap"
)

func startNats(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("skip nats integration test in short mode")
	}
	ctx := context.Background()
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "nats:2-alpine",
			ExposedPorts: []string{"4222/tcp"},
			WaitingFor:   wait.ForListeningPort("4222/tcp"),
		},
		Started: true,
	})
	if err != nil {
		t.Skipf("docker unavailable: %v", err)
	}
	t.Cleanup(func() { _ = c.Terminate(context.Background()) })
	ep, err := c.Endpoint(ctx, "nats")
	require.NoError(t, err)
	return ep
}

// newNatsNode: NATS broker (via the mq component) + redis presence, the
// combination used by the project.
func newNatsNode(t *testing.T, natsURL, redisAddr string) (*node, mq.NatsMQ) {
	t.Helper()
	natsMQ := mq.NewNatsMQ(&mq.NatsConfig{Active: true, URLs: []string{natsURL}}, zap.NewNop())
	require.NoError(t, natsMQ.Init())

	client := goredis.NewClient(&goredis.Options{Addr: redisAddr})
	t.Cleanup(func() { _ = client.Close() })

	cfg := testConfig()
	b := natsbroker.New(func() *nats.Conn { return natsMQ.Conn() }, zap.NewNop())
	p := redispresence.New(redispresence.Config{Prefix: "natstest", TTL: 3 * time.Second},
		func() goredis.UniversalClient { return client }, zap.NewNop())
	hub := NewClusterHub(cfg, b, p, zap.NewNop())
	require.NoError(t, hub.Init())

	tr := newFakeTransport()
	srv := NewServer(cfg, tr, hub, HandlerRegistrars{echoHandlers{}}, zap.NewNop())
	go srv.Start()
	return &node{hub: hub, server: srv, tr: tr}, natsMQ
}

func TestNatsClusterDelivery(t *testing.T) {
	natsURL := startNats(t)
	redisAddr := startRedis(t)

	n1, mq1 := newNatsNode(t, natsURL, redisAddr)
	n2, mq2 := newNatsNode(t, natsURL, redisAddr)
	t.Cleanup(func() {
		closeNode(n1)
		closeNode(n2)
		_ = mq1.Close(context.Background())
		_ = mq2.Close(context.Background())
	})

	ca, sidA := login(t, n1, "alice", true)
	cb, sidB := login(t, n2, "bob", true)
	ca.primary.send(reqJoin, "lobby")
	cb.primary.send(reqJoin, "lobby")
	require.Eventually(t, func() bool {
		n, _ := n2.hub.GroupCount(context.Background(), "lobby")
		return n == 2
	}, 3*time.Second, 20*time.Millisecond)

	ctx := context.Background()

	// group publish from node 1 reaches bob on node 2 (Subscribe flushes, so no retry is needed)
	require.NoError(t, n1.hub.PublishGroup(ctx, "lobby", respGroup, []byte("hi"), WithExclude(sidA)))
	m := cb.primary.recv(t)
	assert.Equal(t, respGroup, m.Type)
	assert.Equal(t, "hi", string(m.Payload))

	// user and session targeting across nodes
	require.NoError(t, n2.hub.SendToUser(ctx, "alice", respNotify, []byte("to-alice")))
	assert.Equal(t, "to-alice", string(ca.primary.recv(t).Payload))
	require.NoError(t, n1.hub.SendToSession(ctx, sidB, respNotify, []byte("to-bob")))
	assert.Equal(t, "to-bob", string(cb.primary.recv(t).Payload))

	// broadcast to everyone
	require.NoError(t, n1.hub.BroadcastAll(ctx, respNotify, []byte("all")))
	assert.Equal(t, "all", string(ca.primary.recv(t).Payload))
	assert.Equal(t, "all", string(cb.primary.recv(t).Payload))

	// kick across nodes
	require.NoError(t, n1.hub.Kick(ctx, sidB, "admin"))
	select {
	case <-cb.conn.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("not kicked")
	}
	require.Eventually(t, func() bool {
		online, _ := n1.hub.IsOnline(ctx, "bob")
		return !online
	}, 3*time.Second, 20*time.Millisecond)
}
