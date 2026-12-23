package grpcserver_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/grpcserver"
	"github.com/thor0155/go-framework/grpcx"
	"github.com/thor0155/go-framework/tracing"
	"github.com/thor0155/go-framework/tracing/tracingtest"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	testpb "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/test/bufconn"
)

// A call made in a trace continues it on the server: the client span is the
// child of the caller's, the server span the child of the client's, and the
// server's log line carries the trace id.
func TestCallCarriesTheTrace(t *testing.T) {
	rec := tracingtest.New(t)
	core, logs := observer.New(zap.InfoLevel)
	srv, err := grpcserver.New(&grpcserver.GrpcServerConfig{}, grpcserver.ServiceRegistries{registry{}},
		grpcserver.Interceptors{}, nil, rec, zap.New(core))
	require.NoError(t, err)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Server().Serve(lis) }()
	t.Cleanup(func() { srv.Server().Stop() })
	cc, err := grpcx.Dial("test", "passthrough:///bufnet", time.Second, rec.GRPCDialOption(),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cc.Close(context.Background()) })

	ctx, req := rec.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	_, err = testpb.NewTestServiceClient(cc).UnaryCall(ctx, &testpb.SimpleRequest{})
	require.NoError(t, err)
	req.End()
	_, err = healthpb.NewHealthClient(cc).Check(ctx, &healthpb.HealthCheckRequest{})
	require.NoError(t, err)

	var client, server trace.SpanContext
	var serverParent trace.SpanID
	require.Eventually(t, func() bool { // the server span ends after the answer went out
		for _, s := range rec.Named("grpc.testing.TestService/UnaryCall") {
			if s.SpanContext().TraceID() != req.SpanContext().TraceID() {
				continue
			}
			switch s.SpanKind() {
			case trace.SpanKindClient:
				client = s.SpanContext()
				assert.Equal(t, req.SpanContext().SpanID(), s.Parent().SpanID())
			case trace.SpanKindServer:
				server, serverParent = s.SpanContext(), s.Parent().SpanID()
			}
		}
		return client.IsValid() && server.IsValid()
	}, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, client.SpanID(), serverParent)

	for _, s := range rec.Named("grpc.health.v1.Health/Check") {
		assert.NotEqual(t, trace.SpanKindServer, s.SpanKind(), "the server traces no health check")
	}
	traced := logs.FilterField(zap.String(tracing.TraceIDKey, req.SpanContext().TraceID().String())).All()
	assert.Len(t, traced, 1, "the call's log line")
}

// Inactive, neither side of a call gets a span, and the trace is not sent to
// the server.
func TestCallUntracedWhenInactive(t *testing.T) {
	rec := tracingtest.New(t) // only for the caller's own span
	srv, err := grpcserver.New(&grpcserver.GrpcServerConfig{}, grpcserver.ServiceRegistries{registry{}},
		grpcserver.Interceptors{}, nil, tracing.Disabled(), zap.NewNop())
	require.NoError(t, err)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Server().Serve(lis) }()
	t.Cleanup(func() { srv.Server().Stop() })
	cc, err := grpcx.Dial("test", "passthrough:///bufnet", time.Second, tracing.Disabled().GRPCDialOption(),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cc.Close(context.Background()) })

	before := len(rec.Ended())
	ctx, req := rec.Tracer("test").Start(context.Background(), "request", trace.WithSpanKind(trace.SpanKindServer))
	_, err = testpb.NewTestServiceClient(cc).UnaryCall(ctx, &testpb.SimpleRequest{})
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond) // a server span would end after the answer
	assert.Len(t, rec.Ended(), before)
	req.End()
}
