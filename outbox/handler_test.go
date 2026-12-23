package outbox

import (
	"context"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/mq"
	"github.com/thor0155/go-framework/testenv"
	"go.uber.org/zap"
)

var natsEnv testenv.NATS

func msgs(topics ...string) []*Message {
	var out []*Message
	for i, t := range topics {
		out = append(out, &Message{ID: uint64(i + 1), Topic: t, Payload: []byte(t)})
	}
	return out
}

// connect returns a NatsMQ on the test server and creates a stream named
// stream that stores stream.>.
func connect(t *testing.T, stream string) mq.NatsMQ {
	t.Helper()
	cfg := &mq.NatsConfig{Active: true, URLs: []string{natsEnv.URL(t)}}
	cfg.ApplyDefaults()
	m := mq.NewNatsMQ(cfg, zap.NewNop())
	require.NoError(t, m.Init())
	t.Cleanup(func() { _ = m.Close(context.Background()) })
	_, err := m.JetStream().CreateStream(context.Background(), jetstream.StreamConfig{
		Name: stream, Subjects: []string{stream + ".>"},
	})
	require.NoError(t, err)
	return m
}

func streamMsgs(t *testing.T, m mq.NatsMQ, stream string) uint64 {
	t.Helper()
	s, err := m.JetStream().Stream(context.Background(), stream)
	require.NoError(t, err)
	info, err := s.Info(context.Background())
	require.NoError(t, err)
	return info.State.Msgs
}

func TestJetStreamHandlerPublishes(t *testing.T) {
	m := connect(t, "pubs")
	h := JetStreamHandler(m, nil, "svc", 0)
	n, err := h.Handle(context.Background(), msgs("pubs.a", "pubs.b", "pubs.c"))
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	assert.EqualValues(t, 3, streamMsgs(t, m, "pubs"))
}

// A batch handed over again (published, then a crash before it was marked
// done) is dropped by the stream: same message IDs.
func TestJetStreamHandlerDeduplicates(t *testing.T) {
	m := connect(t, "dups")
	h := JetStreamHandler(m, nil, "svc", 0)
	for range 2 {
		n, err := h.Handle(context.Background(), msgs("dups.a", "dups.b"))
		require.NoError(t, err)
		assert.Equal(t, 2, n)
	}
	assert.EqualValues(t, 2, streamMsgs(t, m, "dups"))
	// another table's messages with the same IDs are kept
	n, err := JetStreamHandler(m, nil, "other", 0).Handle(context.Background(), msgs("dups.a"))
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.EqualValues(t, 3, streamMsgs(t, m, "dups"))
}

// Publishing stops at the first message no stream stores; the ones before it
// count.
func TestJetStreamHandlerStopsAtFailure(t *testing.T) {
	m := connect(t, "part")
	h := JetStreamHandler(m, nil, "svc", time.Second)
	n, err := h.Handle(context.Background(), msgs("part.a", "nostream.b", "part.c"))
	require.Error(t, err)
	assert.Equal(t, 1, n)
	assert.EqualValues(t, 1, streamMsgs(t, m, "part"))
}

func TestJetStreamHandlerNotConnected(t *testing.T) {
	m := mq.NewNatsMQ(&mq.NatsConfig{}, zap.NewNop()) // no Init
	n, err := JetStreamHandler(m, nil, "svc", 0).Handle(context.Background(), msgs("a"))
	require.Error(t, err)
	assert.Equal(t, 0, n)
}
