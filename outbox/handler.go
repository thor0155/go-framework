package outbox

import (
	"context"
	"strconv"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/thor0155/go-framework/mq"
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
func JetStreamHandler(m mq.NatsMQ, msgIDPrefix string, timeout time.Duration) Handler {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return HandlerFunc(func(ctx context.Context, msgs []*Message) (int, error) {
		js := m.JetStream()
		if js == nil {
			return 0, errors.New("outbox: nats not connected")
		}
		for i, msg := range msgs {
			pctx, cancel := context.WithTimeout(ctx, timeout)
			_, err := js.Publish(pctx, msg.Topic, msg.Payload,
				jetstream.WithMsgID(msgIDPrefix+"-"+strconv.FormatUint(msg.ID, 10)))
			cancel()
			if err != nil {
				return i, errors.Wrapf(err, "outbox: publish %s", msg.Topic)
			}
		}
		return len(msgs), nil
	})
}
