// Package redis implements broker.Broker with Redis Pub/Sub.
//
// All subjects share one PubSub connection; go-redis re-subscribes
// automatically after reconnects. Messages published while the connection is
// down are lost (at-most-once).
package redis

import (
	"context"
	"sync"

	"github.com/cockroachdb/errors"
	goredis "github.com/redis/go-redis/v9"
	"github.com/thor0155/go-framework/realtime/broker"
	"go.uber.org/zap"
)

const (
	Name              = "redis"
	defaultBufferSize = 1024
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
	ch := b.ps.Channel(goredis.WithChannelSize(defaultBufferSize))
	go b.loop(ch)
	return nil
}

func (b *Broker) loop(ch <-chan *goredis.Message) {
	defer close(b.done)
	for msg := range ch {
		b.registry.Dispatch(msg.Channel, []byte(msg.Payload))
	}
}

func (b *Broker) Publish(ctx context.Context, subject string, data []byte) error {
	return errors.WithStack(b.client.Publish(ctx, subject, data).Err())
}

func (b *Broker) Subscribe(ctx context.Context, subject string, h broker.Handler) (broker.Subscription, error) {
	b.subMu.Lock()
	defer b.subMu.Unlock()

	id, first := b.registry.Add(subject, h)
	if first {
		if err := b.ps.Subscribe(ctx, subject); err != nil {
			b.registry.Remove(subject, id)
			return nil, errors.WithStack(err)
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
