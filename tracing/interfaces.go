package tracing

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/stats"
)

// The interfaces a component takes, each the least it needs. *Tracing
// implements them all; inactive, each steps aside as its doc says.

// Tracers gives the tracer of an instrumentation, for spans a component
// starts itself. Inactive: a no-op tracer.
type Tracers interface {
	Tracer(name string) trace.Tracer
}

// Propagator carries a trace across a process boundary as text key/values:
// the traceparent, tracestate and baggage of W3C Trace Context.
type Propagator interface {
	// Inject writes the trace of ctx's span into carrier. Inactive, or ctx in
	// no trace: writes nothing.
	Inject(ctx context.Context, carrier propagation.TextMapCarrier)
	// Extract returns ctx in the trace carrier holds, so the spans started in
	// it are children of the sender's. Inactive, or none held: ctx as is.
	Extract(ctx context.Context, carrier propagation.TextMapCarrier) context.Context
}

// Messaging starts the spans of publishing and handling messages, whatever
// the broker (Message). Inactive: ctx as is and a no-op span, nothing
// injected.
type Messaging interface {
	// StartPublish starts the producer span "send <destination>" in ctx's
	// trace and injects it into m.Carrier. End it when the publish returns.
	StartPublish(ctx context.Context, m Message) (context.Context, trace.Span)
	// StartConsume starts the consumer span "process <destination>", a child
	// of the publish that m.Carrier holds, or in a new trace. Handle the
	// message in the returned context, and end the span when done.
	StartConsume(ctx context.Context, m Message) (context.Context, trace.Span)
}

// SQLBinder opens a database through its database/sql driver's connector, so
// that this package builds no driver. system is the OpenTelemetry name of the
// database ("mysql", "postgresql"). Inactive: the plain connector.
type SQLBinder interface {
	OpenSQL(c driver.Connector, system string) *sql.DB
}

// RedisBinder hooks a Redis client. Inactive: no hook.
type RedisBinder interface {
	BindRedis(c redis.UniversalClient) error
}

// HTTPServerBinder gives the Gin middleware of the server spans; skip leaves
// a request out (nil: none). Inactive: none, so r.Use(b.GinMiddleware(skip)...)
// adds nothing.
type HTTPServerBinder interface {
	GinMiddleware(skip func(*gin.Context) bool) []gin.HandlerFunc
}

// HTTPClientBinder wraps an HTTP transport in client spans that carry the
// trace to the server. Inactive: base as is.
type HTTPClientBinder interface {
	HTTPTransport(base http.RoundTripper) http.RoundTripper
}

// GRPCServerBinder gives the server option of the server spans; skip leaves a
// call out (nil: none). Inactive: an empty option.
type GRPCServerBinder interface {
	GRPCServerOption(skip func(*stats.RPCTagInfo) bool) grpc.ServerOption
}

// GRPCClientBinder gives the dial option of the client spans that carry the
// trace to the server. Inactive: an empty option.
type GRPCClientBinder interface {
	GRPCDialOption() grpc.DialOption
}

// Provider is every interface at once, what tracing.ProvideSet binds them
// from.
type Provider interface {
	Tracers
	Propagator
	Messaging
	SQLBinder
	RedisBinder
	HTTPServerBinder
	HTTPClientBinder
	GRPCServerBinder
	GRPCClientBinder
}
