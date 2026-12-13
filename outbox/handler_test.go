package outbox

import (
	"context"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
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
	if err := m.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close(context.Background()) })
	if _, err := m.JetStream().CreateStream(context.Background(), jetstream.StreamConfig{
		Name: stream, Subjects: []string{stream + ".>"},
	}); err != nil {
		t.Fatal(err)
	}
	return m
}

func streamMsgs(t *testing.T, m mq.NatsMQ, stream string) uint64 {
	t.Helper()
	s, err := m.JetStream().Stream(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return info.State.Msgs
}

func TestJetStreamHandlerPublishes(t *testing.T) {
	m := connect(t, "pubs")
	h := JetStreamHandler(m, "svc", 0)
	n, err := h.Handle(context.Background(), msgs("pubs.a", "pubs.b", "pubs.c"))
	if n != 3 || err != nil {
		t.Fatalf("n=%d err=%v, want 3 and no error", n, err)
	}
	if got := streamMsgs(t, m, "pubs"); got != 3 {
		t.Fatalf("stream has %d messages, want 3", got)
	}
}

// A batch handed over again (published, then a crash before it was marked
// done) is dropped by the stream: same message IDs.
func TestJetStreamHandlerDeduplicates(t *testing.T) {
	m := connect(t, "dups")
	h := JetStreamHandler(m, "svc", 0)
	for range 2 {
		if n, err := h.Handle(context.Background(), msgs("dups.a", "dups.b")); n != 2 || err != nil {
			t.Fatalf("n=%d err=%v, want 2 and no error", n, err)
		}
	}
	if got := streamMsgs(t, m, "dups"); got != 2 {
		t.Fatalf("stream has %d messages, want 2", got)
	}
	// another table's messages with the same IDs are kept
	if n, err := JetStreamHandler(m, "other", 0).Handle(context.Background(), msgs("dups.a")); n != 1 || err != nil {
		t.Fatalf("n=%d err=%v, want 1 and no error", n, err)
	}
	if got := streamMsgs(t, m, "dups"); got != 3 {
		t.Fatalf("stream has %d messages, want 3", got)
	}
}

// Publishing stops at the first message no stream stores; the ones before it
// count.
func TestJetStreamHandlerStopsAtFailure(t *testing.T) {
	m := connect(t, "part")
	h := JetStreamHandler(m, "svc", time.Second)
	n, err := h.Handle(context.Background(), msgs("part.a", "nostream.b", "part.c"))
	if n != 1 || err == nil {
		t.Fatalf("n=%d err=%v, want 1 and an error", n, err)
	}
	if got := streamMsgs(t, m, "part"); got != 1 {
		t.Fatalf("stream has %d messages, want 1", got)
	}
}

func TestJetStreamHandlerNotConnected(t *testing.T) {
	m := mq.NewNatsMQ(&mq.NatsConfig{}, zap.NewNop()) // no Init
	n, err := JetStreamHandler(m, "svc", 0).Handle(context.Background(), msgs("a"))
	if n != 0 || err == nil {
		t.Fatalf("n=%d err=%v, want 0 and an error", n, err)
	}
}
