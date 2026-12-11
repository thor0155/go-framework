// Package nats implements broker.Broker with NATS core pub/sub.
//
// The connection is owned by the mq.NatsMQ component; this broker only
// manages its own subscriptions. NATS core is at-most-once, matching the
// broker contract. Each subscription is delivered on its own goroutine, in
// order.
package nats

import (
	"context"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/nats-io/nats.go"
	"github.com/thor0155/go-framework/realtime/broker"
	"go.uber.org/zap"
)

const (
	Name = "nats"
	// pending limits per subscription before messages are dropped (slow consumer)
	pendingMsgsLimit  = 65536
	pendingBytesLimit = 64 << 20
	flushTimeout      = 5 * time.Second
)

// ConnProvider returns the NATS connection. It is resolved at Start time
// because the connection is created during the mq component's Init.
type ConnProvider = func() *nats.Conn

type Broker struct {
	provider ConnProvider
	logger   *zap.Logger
	conn     *nats.Conn

	mu   sync.Mutex
	subs map[*nats.Subscription]struct{}
}

var _ broker.Broker = (*Broker)(nil)

func New(provider ConnProvider, logger *zap.Logger) *Broker {
	return &Broker{
		provider: provider,
		logger:   logger.Named("broker-nats"),
		subs:     make(map[*nats.Subscription]struct{}),
	}
}

func (b *Broker) Name() string { return Name }

func (b *Broker) Start(context.Context) error {
	b.conn = b.provider()
	if b.conn == nil {
		return errors.New("broker nats: connection is nil (is components.mq.nats active?)")
	}
	return nil
}

func (b *Broker) Publish(_ context.Context, subject string, data []byte) error {
	return errors.WithStack(b.conn.Publish(subject, data))
}

func (b *Broker) Subscribe(ctx context.Context, subject string, h broker.Handler) (broker.Subscription, error) {
	sub, err := b.conn.Subscribe(subject, func(m *nats.Msg) {
		h(m.Subject, m.Data)
	})
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if err := sub.SetPendingLimits(pendingMsgsLimit, pendingBytesLimit); err != nil {
		_ = sub.Unsubscribe()
		return nil, errors.WithStack(err)
	}
	// make sure the server registered the interest before returning, so a
	// publish right after Subscribe is not missed
	flushCtx, cancel := context.WithTimeout(ctx, flushTimeout)
	err = b.conn.FlushWithContext(flushCtx)
	cancel()
	if err != nil {
		b.logger.Warn("flush after subscribe", zap.String("subject", subject), zap.Error(err))
	}

	b.mu.Lock()
	b.subs[sub] = struct{}{}
	b.mu.Unlock()

	return broker.NewFuncSubscription(func(context.Context) error {
		b.mu.Lock()
		delete(b.subs, sub)
		b.mu.Unlock()
		if err := sub.Unsubscribe(); err != nil && !errors.Is(err, nats.ErrConnectionClosed) && !errors.Is(err, nats.ErrBadSubscription) {
			return errors.WithStack(err)
		}
		return nil
	}), nil
}

// Close removes this broker's subscriptions. The connection itself is closed
// (drained) by the mq component afterwards.
func (b *Broker) Close(context.Context) error {
	b.mu.Lock()
	subs := b.subs
	b.subs = make(map[*nats.Subscription]struct{})
	b.mu.Unlock()

	var errs error
	for sub := range subs {
		if err := sub.Unsubscribe(); err != nil && !errors.Is(err, nats.ErrConnectionClosed) && !errors.Is(err, nats.ErrBadSubscription) {
			errs = errors.CombineErrors(errs, err)
		}
	}
	return errs
}
