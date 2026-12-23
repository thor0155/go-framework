package grpcx

import (
	"context"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/thor0155/go-framework/metrics"
	"github.com/thor0155/go-framework/tracing"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// internalToken sends the internal token with every call.
type internalToken string

func (t internalToken) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{AuthorizationKey: "Bearer " + string(t)}, nil
}

// RequireTransportSecurity is false: calls stay inside the cluster network.
func (internalToken) RequireTransportSecurity() bool { return false }

// WithInternalToken sends the shared secret the server's
// InternalTokenUnaryServerInterceptor checks.
func WithInternalToken(token string) grpc.DialOption {
	return grpc.WithPerRPCCredentials(internalToken(token))
}

// TimeoutUnaryClientInterceptor bounds a call that has no deadline yet.
func TimeoutUnaryClientInterceptor(timeout time.Duration) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if _, ok := ctx.Deadline(); !ok && timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		return invoker(ctx, method, req, reply, cc, opts...)
	}
}

// ErrorUnaryClientInterceptor turns a call's error into a *Refused or an
// unknown outcome with FromStatusError.
func ErrorUnaryClientInterceptor() grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		return FromStatusError(method, invoker(ctx, method, req, reply, cc, opts...))
	}
}

// roundRobin spreads calls over every address the target resolves to: with
// a "dns:///" target and a headless Kubernetes Service, over every pod. With
// a ClusterIP Service it resolves to one address, and the connection stays
// on the pod it reached until the server ends it (see grpcserver's
// maxConnectionAge).
const roundRobin = `{"loadBalancingConfig":[{"round_robin":{}}]}`

// ClientConn is a client connection that closes with the lifecycle
// (obj.Closeable).
type ClientConn struct {
	*grpc.ClientConn
	name string
}

// Name implements obj.Object.
func (c *ClientConn) Name() string { return c.name }

// Close implements obj.Closeable.
func (c *ClientConn) Close(context.Context) error { return c.ClientConn.Close() }

// WithMetrics counts the connection's unary calls, codes and times in m
// (package metrics). Given to Dial, its interceptor comes after Dial's: it
// sees the call's own status, before ErrorUnaryClientInterceptor turns it
// into an error, and a timeout as DeadlineExceeded. Streaming calls take
// grpc.WithChainStreamInterceptor(m.GRPCClient().StreamClientInterceptor()).
func WithMetrics(m *metrics.Registry) grpc.DialOption {
	return grpc.WithChainUnaryInterceptor(m.GRPCClient().UnaryClientInterceptor())
}

// Dial creates a connection to target (e.g. "dns:///platform:9090") named
// name in the lifecycle: plaintext, round robin over the target's addresses,
// each unary call bounded by timeout unless its context has a deadline, and
// errors turned into *Refused or unknown outcomes, and, when the process
// traces (package tracing), a client span per call that carries the caller's
// trace to the server. opts come
// after these, so
// WithInternalToken, WithMetrics and other options add to them. It does not connect
// until the first call.
func Dial(name, target string, timeout time.Duration, opts ...grpc.DialOption) (*ClientConn, error) {
	all := append([]grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultServiceConfig(roundRobin),
		grpc.WithChainUnaryInterceptor(ErrorUnaryClientInterceptor(), TimeoutUnaryClientInterceptor(timeout)),
		grpc.WithStatsHandler(tracing.StatsHandler(otelgrpc.NewClientHandler())),
	}, opts...)
	cc, err := grpc.NewClient(target, all...)
	if err != nil {
		return nil, errors.Wrapf(err, "grpc client %s", name)
	}
	return &ClientConn{ClientConn: cc, name: "grpc-client-" + name}, nil
}
