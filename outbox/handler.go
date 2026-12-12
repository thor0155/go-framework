package outbox

import (
	"context"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/thor0155/go-framework/mq"
)

// Handler processes the pending messages of a Route.
//
// Handle gets up to the route's BatchSize messages in ID order and returns n: the
// first n messages were handled and are marked done; the rest are handed over
// again on a later run. A non-nil error is logged; n still counts, so a
// Handler that failed part way reports what it finished.
//
// Handle runs inside the transaction that locks the messages, so other
// replicas skip them meanwhile. A slow Handler (an HTTP call per message)
// holds the locks and a database connection that long: give its route a
// small BatchSize. A route's messages are handled in order, so one that keeps
// failing holds back the route's later messages (not other routes') until it
// succeeds.
type Handler interface {
	Handle(ctx context.Context, msgs []*Message) (n int, err error)
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ctx context.Context, msgs []*Message) (int, error)

func (f HandlerFunc) Handle(ctx context.Context, msgs []*Message) (int, error) { return f(ctx, msgs) }

// Publisher sends messages; *nats.Conn is one.
type Publisher interface {
	Publish(subject string, data []byte) error
	// FlushTimeout returns once the server has everything published so far.
	FlushTimeout(timeout time.Duration) error
}

// NATS returns the connection of m as a Publisher, or nil before m connected.
func NATS(m mq.NatsMQ) func() Publisher {
	return func() Publisher {
		if c := m.Conn(); c != nil {
			return c
		}
		return nil
	}
}

// NATSHandler publishes each message to the subject named by its topic. It
// reports messages handled only once the server confirmed them (a flush
// within flushTimeout; 0 means 2s).
func NATSHandler(pub func() Publisher, flushTimeout time.Duration) Handler {
	if flushTimeout <= 0 {
		flushTimeout = 2 * time.Second
	}
	return HandlerFunc(func(_ context.Context, msgs []*Message) (int, error) {
		p := pub()
		if p == nil {
			return 0, errors.New("outbox: NATS not connected")
		}
		n := 0
		var pubErr error
		for _, m := range msgs {
			if pubErr = p.Publish(m.Topic, m.Payload); pubErr != nil {
				break
			}
			n++
		}
		if n == 0 {
			return 0, errors.Wrap(pubErr, "outbox: publish")
		}
		if err := p.FlushTimeout(flushTimeout); err != nil {
			return 0, errors.Wrap(err, "outbox: flush")
		}
		return n, errors.Wrap(pubErr, "outbox: publish") // nil when all were sent
	})
}
