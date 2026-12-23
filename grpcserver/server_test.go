package grpcserver_test

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/errorx"
	"github.com/thor0155/go-framework/grpcserver"
	"github.com/thor0155/go-framework/grpcx"
	"github.com/thor0155/go-framework/metrics"
	"go.uber.org/zap/zaptest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	testpb "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

const token = "s3cret"

const codeInsufficient errorx.ErrorCode = "InsufficientBalance"

func init() { grpcx.RegisterCode(codeInsufficient, codes.FailedPrecondition) }

// testService answers UnaryCall by the request's fill_username flag and
// response_size: 0 ok, 1 NotFound, 2 an application code, 3 an internal
// error, 4 a panic, 5 blocks until the call ends, 6 a refusal from an
// upstream service, passed on.
type testService struct {
	testpb.UnimplementedTestServiceServer
}

func (testService) UnaryCall(ctx context.Context, req *testpb.SimpleRequest) (*testpb.SimpleResponse, error) {
	switch req.GetResponseSize() {
	case 1:
		return nil, errorx.NotFoundError
	case 2:
		return nil, errorx.Errorf(codeInsufficient, "balance too low")
	case 3:
		return nil, errors.New("db is down: secret detail")
	case 4:
		panic("boom")
	case 5:
		<-ctx.Done()
		return nil, ctx.Err()
	case 6:
		return nil, &grpcx.Refused{Status: codes.NotFound, ErrorCode: "PlayerNotFound", Message: "no such player"}
	}
	return &testpb.SimpleResponse{Username: "ok"}, nil
}

type registry struct{}

func (registry) Register(s grpc.ServiceRegistrar) { testpb.RegisterTestServiceServer(s, testService{}) }

// start serves a server with the internal token on an in-memory listener
// and returns it with a dialer for clients.
func start(t *testing.T) (*grpcserver.GrpcServer, func(...grpc.DialOption) *grpcx.ClientConn) {
	return startWith(t, metrics.New())
}

// startWith is start recording into m.
func startWith(t *testing.T, m *metrics.Registry) (*grpcserver.GrpcServer, func(...grpc.DialOption) *grpcx.ClientConn) {
	t.Helper()
	srv, err := grpcserver.New(&grpcserver.GrpcServerConfig{}, grpcserver.ServiceRegistries{registry{}},
		grpcserver.Interceptors{
			Unary:  []grpc.UnaryServerInterceptor{grpcx.InternalTokenUnaryServerInterceptor(token)},
			Stream: []grpc.StreamServerInterceptor{grpcx.InternalTokenStreamServerInterceptor(token)},
		}, m, nil, zaptest.NewLogger(t))
	require.NoError(t, err)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Server().Serve(lis) }()
	t.Cleanup(func() { srv.Server().Stop() })
	dial := func(opts ...grpc.DialOption) *grpcx.ClientConn {
		opts = append([]grpc.DialOption{grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		})}, opts...)
		cc, err := grpcx.Dial("test", "passthrough:///bufnet", time.Second, opts...)
		require.NoError(t, err)
		t.Cleanup(func() { _ = cc.Close(context.Background()) })
		return cc
	}
	return srv, dial
}

func call(t *testing.T, cc *grpcx.ClientConn, kind int32) (*testpb.SimpleResponse, error) {
	t.Helper()
	return testpb.NewTestServiceClient(cc).UnaryCall(context.Background(), &testpb.SimpleRequest{ResponseSize: kind})
}

func TestUnaryCall(t *testing.T) {
	_, dial := start(t)
	cc := dial(grpcx.WithInternalToken(token))

	t.Run("ok", func(t *testing.T) {
		res, err := call(t, cc, 0)
		require.NoError(t, err)
		assert.Equal(t, "ok", res.GetUsername())
	})

	refusals := []struct {
		name   string
		kind   int32
		status codes.Code
		code   errorx.ErrorCode
	}{
		{"errorx code", 1, codes.NotFound, errorx.ErrorCodeNotFound},
		{"registered application code", 2, codes.FailedPrecondition, codeInsufficient},
		{"refusal passed on", 6, codes.NotFound, "PlayerNotFound"},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			_, err := call(t, cc, tc.kind)
			r, ok := grpcx.AsRefused(err)
			require.True(t, ok, "want a refusal, got %v", err)
			assert.Equal(t, tc.status, r.Status)
			assert.Equal(t, tc.code, r.ErrorCode)
			assert.Equal(t, tc.code, errorx.GetCode(err))
		})
	}

	unknown := []struct {
		name   string
		kind   int32
		status codes.Code
	}{
		{"internal error hides its message", 3, codes.Internal},
		{"panic", 4, codes.Internal},
		{"client timeout", 5, codes.DeadlineExceeded},
	}
	for _, tc := range unknown {
		t.Run(tc.name, func(t *testing.T) {
			_, err := call(t, cc, tc.kind)
			require.Error(t, err)
			_, refused := grpcx.AsRefused(err)
			assert.False(t, refused, "the outcome is unknown: %v", err)
			st, _ := status.FromError(err)
			assert.Equal(t, tc.status, st.Code())
			assert.NotContains(t, err.Error(), "secret detail")
		})
	}

	t.Run("serves after a panic", func(t *testing.T) {
		_, err := call(t, cc, 0)
		require.NoError(t, err)
	})
}

func TestInternalToken(t *testing.T) {
	_, dial := start(t)

	for name, opts := range map[string][]grpc.DialOption{
		"missing": nil,
		"wrong":   {grpcx.WithInternalToken("guess")},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := call(t, dial(opts...), 0)
			r, ok := grpcx.AsRefused(err)
			require.True(t, ok, "want a refusal, got %v", err)
			assert.Equal(t, codes.PermissionDenied, r.Status)
			assert.Equal(t, errorx.ErrorCodeForbidden, r.ErrorCode)
		})
	}

	t.Run("health needs no token", func(t *testing.T) {
		res, err := healthpb.NewHealthClient(dial()).Check(context.Background(), &healthpb.HealthCheckRequest{})
		require.NoError(t, err)
		assert.Equal(t, healthpb.HealthCheckResponse_SERVING, res.GetStatus())
	})
}

func TestEmptyTokenRejectsEveryCall(t *testing.T) {
	srv, err := grpcserver.New(&grpcserver.GrpcServerConfig{}, grpcserver.ServiceRegistries{registry{}},
		grpcserver.Interceptors{Unary: []grpc.UnaryServerInterceptor{grpcx.InternalTokenUnaryServerInterceptor("")}},
		nil, nil, zaptest.NewLogger(t))
	require.NoError(t, err)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Server().Serve(lis) }()
	t.Cleanup(func() { srv.Server().Stop() })
	cc, err := grpcx.Dial("test", "passthrough:///bufnet", time.Second, grpcx.WithInternalToken(""),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cc.Close(context.Background()) })

	_, err = call(t, cc, 0)
	r, ok := grpcx.AsRefused(err)
	require.True(t, ok, "want a refusal, got %v", err)
	assert.Equal(t, codes.PermissionDenied, r.Status)
}

func TestClose(t *testing.T) {
	srv, dial := start(t)
	cc := dial(grpcx.WithInternalToken(token))
	_, err := call(t, cc, 0) // connected
	require.NoError(t, err)

	// a call in flight finishes before the server stops
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_, err := testpb.NewTestServiceClient(cc).UnaryCall(ctx, &testpb.SimpleRequest{ResponseSize: 5})
		done <- err
	}()
	time.Sleep(50 * time.Millisecond) // let the call reach the handler
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, srv.Close(ctx))
	st, _ := status.FromError(<-done)
	assert.Equal(t, codes.DeadlineExceeded, st.Code(), "the call ran to its own deadline")

	_, err = call(t, cc, 0)
	require.Error(t, err)
	_, refused := grpcx.AsRefused(err)
	assert.False(t, refused)
}

func TestCloseCutsOffWhenTheContextEnds(t *testing.T) {
	srv, dial := start(t)
	cc := dial(grpcx.WithInternalToken(token))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = testpb.NewTestServiceClient(cc).UnaryCall(ctx, &testpb.SimpleRequest{ResponseSize: 5})
	}()
	time.Sleep(100 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	require.NoError(t, srv.Close(ctx))
	assert.Less(t, time.Since(start), 5*time.Second)
}

// value is the sum of m's series of family name whose labels include want;
// ok is false when none is there.
func value(t *testing.T, m *metrics.Registry, name string, want map[string]string) (v float64, ok bool) {
	t.Helper()
	families, err := m.Gatherer().Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
	series:
		for _, m := range f.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			for k, w := range want {
				if labels[k] != w {
					continue series
				}
			}
			ok = true
			if c := m.GetCounter(); c != nil {
				v += c.GetValue()
			}
			if h := m.GetHistogram(); h != nil {
				v += float64(h.GetSampleCount())
			}
		}
	}
	return v, ok
}

func TestMetrics(t *testing.T) {
	m := metrics.New()
	_, dial := startWith(t, m)
	cc := dial(grpcx.WithInternalToken(token), grpcx.WithMetrics(m))
	method := func(code string) map[string]string {
		return map[string]string{"grpc_service": "grpc.testing.TestService", "grpc_method": "UnaryCall", "grpc_code": code}
	}

	t.Run("every method is there before its first call", func(t *testing.T) {
		_, ok := value(t, m, "grpc_server_handled_total", map[string]string{"grpc_method": "EmptyCall", "grpc_code": "OK"})
		assert.True(t, ok)
	})

	for _, tc := range []struct {
		name string
		kind int32
		code string
	}{
		{"ok", 0, "OK"},
		{"refusal", 1, "NotFound"},
		{"panic", 4, "Internal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := value(t, m, "grpc_server_handled_total", method(tc.code))
			client, _ := value(t, m, "grpc_client_handled_total", method(tc.code))
			timed, _ := value(t, m, "grpc_server_handling_seconds", method(""))
			_, _ = call(t, cc, tc.kind)

			got, _ := value(t, m, "grpc_server_handled_total", method(tc.code))
			assert.Equal(t, server+1, got, "server")
			// the client counts the call's own code, not the error it becomes
			got, _ = value(t, m, "grpc_client_handled_total", method(tc.code))
			assert.Equal(t, client+1, got, "client")
			got, _ = value(t, m, "grpc_server_handling_seconds", method(""))
			assert.Equal(t, timed+1, got, "handling time")
		})
	}
}

func TestWithoutMetrics(t *testing.T) {
	_, dial := startWith(t, nil)
	_, err := call(t, dial(grpcx.WithInternalToken(token)), 0)
	require.NoError(t, err)
}
