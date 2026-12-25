// Package redis implements broker.Broker with Redis Pub/Sub.
//
// All subjects share one PubSub connection; go-redis re-subscribes
// automatically after reconnects. Messages published while the connection is
// down are lost (at-most-once).
//
// Subscribe waits for the server's answer: Redis refuses a channel the user
// may not use (ACL channel rules, NOPERM) with an error reply, which
// go-redis's Channel would drop, leaving a subscription that never receives.
// So the broker reads the connection itself (Receive) and hands the answer to
// the waiting Subscribe.
package redis

import (
	"context"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	goredis "github.com/redis/go-redis/v9"
	"github.com/thor0155/go-framework/realtime/broker"
	"go.uber.org/zap"
)

const (
	Name = "redis"
	// healthCheck: with nothing received for this long, the connection is
	// pinged; a failed ping makes go-redis reconnect and re-subscribe (the
	// same check go-redis's Channel makes).
	healthCheck = 30 * time.Second
	// subscribeTimeout bounds the wait for the server's answer to a
	// SUBSCRIBE when the caller's context has no deadline.
	subscribeTimeout = 10 * time.Second
)

// ClientProvider returns the redis client. It is resolved at Start time
// because the client is created during the database component's Init.
type ClientProvider = func() goredis.UniversalClient

type Broker struct {
	provider ClientProvider
	logger   *zap.Logger
	registry *broker.Registry

	client goredis.UniversalClient
	ps     *goredis.PubSub
	subMu  sync.Mutex // serialises registry changes with native (un)subscribe
	done   chan struct{}

	// the Subscribe waiting for the server's answer: one at a time (subMu)
	pendingMu sync.Mutex
	pending   *pendingSubscribe
}

// pendingSubscribe is a SUBSCRIBE sent and not yet answered.
type pendingSubscribe struct {
	channel string
	result  chan error // buffered: the loop never blocks on it
}

var _ broker.Broker = (*Broker)(nil)

func New(provider ClientProvider, logger *zap.Logger) *Broker {
	return &Broker{
		provider: provider,
		logger:   logger.Named("broker-redis"),
		registry: broker.NewRegistry(),
		done:     make(chan struct{}),
	}
}

func (b *Broker) Name() string { return Name }

func (b *Broker) Start(ctx context.Context) error {
	b.client = b.provider()
	if b.client == nil {
		return errors.New("broker redis: client is nil (is components.db.redis active?)")
	}
	b.ps = b.client.Subscribe(ctx)
	go b.loop()
	return nil
}

// loop reads the PubSub connection until Close: messages go to the
// registry, the answers to a SUBSCRIBE to the Subscribe waiting for them.
func (b *Broker) loop() {
	defer close(b.done)
	ctx := context.Background()
	for {
		msg, err := b.ps.ReceiveTimeout(ctx, healthCheck)
		if err != nil {
			if errors.Is(err, goredis.ErrClosed) {
				return
			}
			b.receiveFailed(ctx, err)
			continue
		}
		switch m := msg.(type) {
		case *goredis.Message:
			b.registry.Dispatch(m.Channel, []byte(m.Payload))
		case *goredis.Subscription:
			if m.Kind == "subscribe" {
				b.answer(m.Channel, nil)
			}
		case *goredis.Pong:
		}
	}
}

// receiveFailed handles an error of Receive: an error reply of the server
// answers the pending SUBSCRIBE, or, with none pending, is a re-subscribe
// after a reconnect that the server refused; a network error or a timeout
// is checked with a ping, which reconnects when the connection is gone.
func (b *Broker) receiveFailed(ctx context.Context, err error) {
	var reply goredis.Error
	if errors.As(err, &reply) {
		if !b.answer("", err) {
			b.logger.Error("redis refused a re-subscription: its subjects receive nothing", zap.Error(err))
		}
		return
	}
	if pingErr := b.ps.Ping(ctx); pingErr != nil && !errors.Is(pingErr, goredis.ErrClosed) {
		b.logger.Warn("pubsub connection lost, reconnecting", zap.Error(err))
		time.Sleep(100 * time.Millisecond) // the server is likely down: no busy loop
	}
}

// answer hands the server's answer to the pending Subscribe: a confirmation
// for its channel, or an error reply (channel ""), which is taken as its own
// since subscriptions are sent one at a time. It reports whether it went to
// one; a confirmation of another channel is a re-subscription's.
func (b *Broker) answer(channel string, err error) bool {
	b.pendingMu.Lock()
	defer b.pendingMu.Unlock()
	p := b.pending
	if p == nil || (err == nil && channel != p.channel) {
		return false
	}
	b.pending = nil
	p.result <- err
	return true
}

func (b *Broker) Publish(ctx context.Context, subject string, data []byte) error {
	return errors.WithStack(b.client.Publish(ctx, subject, data).Err())
}

func (b *Broker) Subscribe(ctx context.Context, subject string, h broker.Handler) (broker.Subscription, error) {
	b.subMu.Lock()
	defer b.subMu.Unlock()

	id, first := b.registry.Add(subject, h)
	if first {
		if err := b.subscribe(ctx, subject); err != nil {
			b.registry.Remove(subject, id)
			return nil, err
		}
	}
	return broker.NewFuncSubscription(func(ctx context.Context) error {
		b.subMu.Lock()
		defer b.subMu.Unlock()
		if b.registry.Remove(subject, id) {
			return errors.WithStack(b.ps.Unsubscribe(ctx, subject))
		}
		return nil
	}), nil
}

// subscribe sends a SUBSCRIBE and waits for the server's answer.
func (b *Broker) subscribe(ctx context.Context, subject string) error {
	p := &pendingSubscribe{channel: subject, result: make(chan error, 1)}
	b.pendingMu.Lock()
	b.pending = p
	b.pendingMu.Unlock()
	drop := func() {
		b.pendingMu.Lock()
		if b.pending == p {
			b.pending = nil
		}
		b.pendingMu.Unlock()
	}

	if err := b.ps.Subscribe(ctx, subject); err != nil {
		drop()
		return errors.WithStack(err)
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, subscribeTimeout)
		defer cancel()
	}
	var err error
	select {
	case err = <-p.result:
		if err == nil {
			return nil
		}
		err = errors.Wrapf(err, "broker redis: subscribe %q", subject)
	case <-ctx.Done():
		drop()
		err = errors.Wrapf(ctx.Err(), "broker redis: subscribe %q: no answer from the server", subject)
	}
	// go-redis keeps the channel to subscribe again after a reconnect:
	// forget it, or each reconnect would ask (and be refused) again
	if unsubErr := b.ps.Unsubscribe(context.Background(), subject); unsubErr != nil {
		b.logger.Warn("unsubscribe after a failed subscribe", zap.String("subject", subject), zap.Error(unsubErr))
	}
	return err
}

func (b *Broker) Close(ctx context.Context) error {
	if b.ps == nil {
		return nil
	}
	b.registry.Clear()
	err := b.ps.Close()
	select {
	case <-b.done:
	case <-ctx.Done():
	}
	return errors.WithStack(err)
}
