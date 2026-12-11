// Package local is an in-process broker for single-node deployments and tests.
package local

import (
	"context"

	"github.com/thor0155/go-framework/realtime/broker"
)

const Name = "local"

type Broker struct {
	registry *broker.Registry
}

var _ broker.Broker = (*Broker)(nil)

func New() *Broker {
	return &Broker{registry: broker.NewRegistry()}
}

func (b *Broker) Name() string { return Name }

func (b *Broker) Start(context.Context) error { return nil }

// Publish delivers synchronously to local handlers.
func (b *Broker) Publish(_ context.Context, subject string, data []byte) error {
	b.registry.Dispatch(subject, data)
	return nil
}

func (b *Broker) Subscribe(_ context.Context, subject string, h broker.Handler) (broker.Subscription, error) {
	id, _ := b.registry.Add(subject, h)
	return broker.NewFuncSubscription(func(context.Context) error {
		b.registry.Remove(subject, id)
		return nil
	}), nil
}

func (b *Broker) Close(context.Context) error {
	b.registry.Clear()
	return nil
}
