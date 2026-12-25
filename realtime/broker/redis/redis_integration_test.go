package redis

import (
	"context"
	"os"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/testenv"
	"go.uber.org/zap"
)

// The Redis server of the tests (testenv), shared by the package.
var redisEnv testenv.Redis

func TestMain(m *testing.M) {
	code := m.Run()
	redisEnv.Stop()
	os.Exit(code)
}

// startBroker starts a broker signed in as a user that may use the channels
// matching allowed alone (an ACL channel rule), and returns it with a client
// of the default user, which may use any channel.
func startBroker(t *testing.T, allowed string) (*Broker, goredis.UniversalClient) {
	t.Helper()
	ctx := context.Background()
	admin := redisEnv.Client(t)
	require.NoError(t, admin.Do(ctx, "ACL", "SETUSER", "svc", "reset", "on", ">pw",
		"&"+allowed, "-@all", "+@pubsub", "+@connection").Err())

	opts := *admin.(*goredis.Client).Options()
	opts.Username, opts.Password = "svc", "pw"
	client := goredis.NewClient(&opts)
	t.Cleanup(func() { _ = client.Close() })

	b := New(func() goredis.UniversalClient { return client }, zap.NewNop())
	require.NoError(t, b.Start(ctx))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = b.Close(ctx)
	})
	return b, admin
}

// receiver collects what a handler is given.
func receiver() (func(string, []byte), <-chan string) {
	got := make(chan string, 16)
	return func(_ string, data []byte) { got <- string(data) }, got
}

func TestSubscribeRefusedByACL(t *testing.T) {
	b, admin := startBroker(t, "ok.*")
	ctx := context.Background()

	h, got := receiver()
	_, err := b.Subscribe(ctx, "denied.x", h)
	require.Error(t, err, "a channel the ACL refuses is not a subscription")
	assert.Contains(t, err.Error(), "NOPERM")
	assert.Contains(t, err.Error(), `"denied.x"`)

	// a refused subscription takes nothing away from the next one
	sub, err := b.Subscribe(ctx, "ok.x", h)
	require.NoError(t, err)

	assert.Zero(t, admin.Publish(ctx, "denied.x", "1").Val(), "nobody listens on the refused channel")
	assert.Equal(t, int64(1), admin.Publish(ctx, "ok.x", "2").Val())
	assert.Equal(t, "2", next(t, got))

	// a second subject, refused again: the broker still works
	_, err = b.Subscribe(ctx, "denied.y", h)
	require.Error(t, err)
	require.NoError(t, sub.Unsubscribe(ctx))
	assert.Eventually(t, func() bool { return admin.Publish(ctx, "ok.x", "3").Val() == 0 },
		time.Second, 20*time.Millisecond, "unsubscribed")
}

func TestPublishRefusedByACL(t *testing.T) {
	b, _ := startBroker(t, "ok.*")
	err := b.Publish(context.Background(), "denied.x", []byte("1"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "NOPERM")
}

func TestSubscriptionsCountPerSubject(t *testing.T) {
	b, admin := startBroker(t, "*")
	ctx := context.Background()

	h1, got1 := receiver()
	h2, got2 := receiver()
	s1, err := b.Subscribe(ctx, "room", h1)
	require.NoError(t, err)
	s2, err := b.Subscribe(ctx, "room", h2)
	require.NoError(t, err)

	require.Equal(t, int64(1), admin.Publish(ctx, "room", "a").Val(), "one native subscription per subject")
	assert.Equal(t, "a", next(t, got1))
	assert.Equal(t, "a", next(t, got2))

	require.NoError(t, s1.Unsubscribe(ctx))
	require.Equal(t, int64(1), admin.Publish(ctx, "room", "b").Val(), "the other handler keeps it")
	assert.Equal(t, "b", next(t, got2))

	require.NoError(t, s2.Unsubscribe(ctx))
	assert.Eventually(t, func() bool { return admin.Publish(ctx, "room", "c").Val() == 0 },
		time.Second, 20*time.Millisecond, "the last one unsubscribes")
}

func TestResubscribesAfterReconnect(t *testing.T) {
	b, admin := startBroker(t, "*")
	ctx := context.Background()

	h, got := receiver()
	_, err := b.Subscribe(ctx, "room", h)
	require.NoError(t, err)

	// the server drops the pubsub connection; go-redis reconnects on the
	// next read and subscribes again
	require.NoError(t, admin.Do(ctx, "CLIENT", "KILL", "USER", "svc").Err())
	require.Eventually(t, func() bool { return admin.Publish(ctx, "room", "back").Val() == 1 },
		5*time.Second, 50*time.Millisecond, "subscribed again after the reconnect")
	assert.Equal(t, "back", next(t, got))
}

// next returns what the handler was given next, failing after a second.
func next(t *testing.T, got <-chan string) string {
	t.Helper()
	select {
	case s := <-got:
		return s
	case <-time.After(time.Second):
		t.Fatal("nothing received")
		return ""
	}
}
