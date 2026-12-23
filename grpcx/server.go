package grpcx

import (
	"context"
	"crypto/subtle"
	"strings"

	"github.com/thor0155/go-framework/tracing"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// ErrorUnaryServerInterceptor turns the errors handlers return into statuses
// with ToStatusError, and logs the internal ones, whose message the caller does
// not get.
func ErrorUnaryServerInterceptor(log *zap.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		return resp, toStatusErrorLogged(ctx, log, info.FullMethod, err)
	}
}

// ErrorStreamServerInterceptor is ErrorUnaryServerInterceptor for streams.
func ErrorStreamServerInterceptor(log *zap.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		return toStatusErrorLogged(ss.Context(), log, info.FullMethod, handler(srv, ss))
	}
}

func toStatusErrorLogged(ctx context.Context, log *zap.Logger, method string, err error) error {
	st, ok := ToStatusError(err)
	if !ok {
		log.Error("internal error", append(tracing.LogFields(ctx), zap.String("grpc.method", method), zap.Error(err))...)
	}
	return st
}

// AuthorizationKey is the metadata key of the internal token, sent as
// "Bearer <token>".
const AuthorizationKey = "authorization"

// openMethods are served without the internal token: probes and tools.
var openMethods = []string{"/grpc.health.v1.Health/", "/grpc.reflection."}

func isOpen(method string) bool {
	for _, p := range openMethods {
		if strings.HasPrefix(method, p) {
			return true
		}
	}
	return false
}

// InternalTokenUnaryServerInterceptor requires the shared secret of
// service-to-service calls, compared in constant time, on every method but
// the health and reflection services'. An empty configured token rejects
// every call.
func InternalTokenUnaryServerInterceptor(token string) grpc.UnaryServerInterceptor {
	want := []byte(token)
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if err := checkToken(ctx, want, info.FullMethod); err != nil {
			return nil, err
		}
		return handler(ctx, req)
	}
}

// InternalTokenStreamServerInterceptor is InternalTokenUnaryServerInterceptor
// for streams.
func InternalTokenStreamServerInterceptor(token string) grpc.StreamServerInterceptor {
	want := []byte(token)
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if err := checkToken(ss.Context(), want, info.FullMethod); err != nil {
			return err
		}
		return handler(srv, ss)
	}
}

func checkToken(ctx context.Context, want []byte, method string) error {
	if isOpen(method) {
		return nil
	}
	var got string
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get(AuthorizationKey); len(v) > 0 {
			got, _ = strings.CutPrefix(v[0], "Bearer ")
		}
	}
	if len(want) == 0 || subtle.ConstantTimeCompare([]byte(got), want) != 1 {
		return status.Error(codes.PermissionDenied, "forbidden")
	}
	return nil
}
