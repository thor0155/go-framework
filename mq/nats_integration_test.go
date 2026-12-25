package mq

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/testenv"
	"go.uber.org/zap"
)

// The NATS server of the integration tests (testenv).
var natsEnv testenv.NATS

func TestMain(m *testing.M) {
	code := m.Run()
	natsEnv.Stop()
	os.Exit(code)
}

func connect(t *testing.T, cfg *NatsConfig) NatsMQ {
	t.Helper()
	cfg.Active = true
	cfg.URLs = []string{natsEnv.URL(t)}
	cfg.ApplyDefaults()
	mq := NewNatsMQ(cfg, zap.NewNop())
	require.NoError(t, mq.Init())
	t.Cleanup(func() { _ = mq.Close(context.Background()) })
	return mq
}

// countOn counts the messages published on subject, seen from a second
// connection.
func countOn(t *testing.T, subject string) *atomic.Int32 {
	t.Helper()
	nc, err := nats.Connect(natsEnv.URL(t))
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	var n atomic.Int32
	_, err = nc.Subscribe(subject, func(*nats.Msg) { n.Add(1) })
	require.NoError(t, err)
	require.NoError(t, nc.Flush())
	return &n
}

// JetStream API replies and the messages a pull consumer fetches come back
// on the configured prefix, never on _INBOX.
func TestInboxPrefixCarriesJetStreamReplies(t *testing.T) {
	own := countOn(t, "_INBOX_test.>")
	shared := countOn(t, "_INBOX.>")
	mq := connect(t, &NatsConfig{InboxPrefix: "_INBOX_test"})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	js := mq.JetStream()
	stream, err := js.CreateStream(ctx, jetstream.StreamConfig{Name: "INBOX_TEST", Subjects: []string{"inbox.test.>"}})
	require.NoError(t, err)
	_, err = js.Publish(ctx, "inbox.test.one", []byte("1"))
	require.NoError(t, err)
	cons, err := stream.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{Durable: "reader"})
	require.NoError(t, err)
	batch, err := cons.Fetch(1, jetstream.FetchMaxWait(5*time.Second))
	require.NoError(t, err)
	var got []string
	for msg := range batch.Messages() {
		got = append(got, string(msg.Data()))
	}
	require.NoError(t, batch.Error())
	assert.Equal(t, []string{"1"}, got)

	assert.Eventually(t, func() bool { return own.Load() >= 4 }, 5*time.Second, 50*time.Millisecond,
		"replies to the stream, publish, consumer and fetch calls")
	assert.Zero(t, shared.Load())
}

func TestInboxPrefixIsCheckedAtInit(t *testing.T) {
	mq := NewNatsMQ(&NatsConfig{Active: true, URLs: []string{natsEnv.URL(t)}, InboxPrefix: "_INBOX.*"}, zap.NewNop())
	assert.ErrorContains(t, mq.Init(), "invalid custom prefix")
}
