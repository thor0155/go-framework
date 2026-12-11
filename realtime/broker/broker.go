// Package broker abstracts the cross-node publish/subscribe channel used by the
// realtime hub.
//
// Guarantees are the lowest common denominator of the supported backends:
// at-most-once delivery, no ordering guarantee across publishers, no
// persistence. Subjects are opaque exact-match strings (no wildcards); callers
// must only use the characters [A-Za-z0-9._-].
package broker

import (
	"context"
)

// Handler receives messages for a subscribed subject. It is called
// sequentially per broker and must not block.
type Handler func(subject string, data []byte)

type Subscription interface {
	Unsubscribe(ctx context.Context) error
}

type Broker interface {
	Name() string
	// Start connects the broker. It is called once by the hub during its Init.
	Start(ctx context.Context) error
	Publish(ctx context.Context, subject string, data []byte) error
	Subscribe(ctx context.Context, subject string, h Handler) (Subscription, error)
	// Close releases all subscriptions and connections.
	Close(ctx context.Context) error
}
