package outbox

import (
	"context"
	"strconv"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/thor0155/go-framework/mq"
	"github.com/thor0155/go-framework/tracing"
)

// Handler processes pending messages for a Worker.
//
// Handle gets up to Config.BatchSize messages in ID order and returns n: the
// first n messages were handled and are marked done; the rest are handed over
// again on a later run. A non-nil error is logged; n still counts, so a
// Handler that failed part way reports what it finished.
//
// Handle runs inside the transaction that locks the messages, so other
// replicas skip them meanwhile. A slow Handler (an HTTP call per message)
// holds the locks and a database connection that long: give its Worker a
// small BatchSize. A Worker's messages are handled in order, so one that keeps
// failing holds back that Worker's later messages (not other scopes') until
// it succeeds.
type Handler interface {
	Handle(ctx context.Context, msgs []*Message) (n int, err error)
}

// PublishTracing is what JetStreamHandler traces through: Extract continues
// the trace a message was written in, StartPublish its publish.
type PublishTracing interface {
	tracing.Propagator
	tracing.Messaging
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ctx context.Context, msgs []*Message) (int, error)

func (f HandlerFunc) Handle(ctx context.Context, msgs []*Message) (int, error) { return f(ctx, msgs) }

// JetStreamHandler publishes each message to the JetStream subject named by
// its topic, in order, and counts a message handled once the stream stored it
// (its PubAck arrived within timeout; 0 means 5s). A subject no stream stores
// fails, and is retried on later runs: streams are infrastructure, created
// outside the service (nats CLI, NACK on Kubernetes, Terraform).
//
// Each message carries the message ID msgIDPrefix + "-" + its ID, so a message
// published again after a crash (stored, but not yet marked done) is dropped
// by the stream within its duplicate window. Give every outbox table that
// publishes to the same stream its own prefix, e.g. "game".
//
// A message written in a trace is published in a producer span of that trace
// ("send <topic>"), started through tr (package tracing), and carries its
// context in the NATS header for the consumer's span; nothing of it when
// tracing is inactive, and nil means tracing.Disabled.
func JetStreamHandler(m mq.NatsMQ, tr PublishTracing, msgIDPrefix string, timeout time.Duration) Handler {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if tr == nil {
		tr = tracing.Disabled()
	}
	return HandlerFunc(func(ctx context.Context, msgs []*Message) (int, error) {
		js := m.JetStream()
		if js == nil {
			return 0, errors.New("outbox: nats not connected")
		}
		for i, msg := range msgs {
			nm := &nats.Msg{Subject: msg.Topic, Data: msg.Payload, Header: nats.Header{}}
			sctx, span := tr.StartPublish(tr.Extract(ctx, msg.TraceCarrier()), mq.PublishMessage(msg.Topic, nm.Header))
			pctx, cancel := context.WithTimeout(sctx, timeout)
			_, err := js.PublishMsg(pctx, nm, jetstream.WithMsgID(msgIDPrefix+"-"+strconv.FormatUint(msg.ID, 10)))
			cancel()
			tracing.End(span, err)
			if err != nil {
				return i, errors.Wrapf(err, "outbox: publish %s", msg.Topic)
			}
		}
		return len(msgs), nil
	})
}
