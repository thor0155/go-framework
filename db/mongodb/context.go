package mongodb

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/mongo"
)

type clientKey struct{}

// WithClient returns a copy of parent that carries client.
func WithClient(parent context.Context, client *mongo.Client) context.Context {
	return context.WithValue(parent, clientKey{}, client)
}

// ClientFrom is the client WithClient put in ctx, or nil.
func ClientFrom(ctx context.Context) *mongo.Client {
	c, _ := ctx.Value(clientKey{}).(*mongo.Client)
	return c
}
