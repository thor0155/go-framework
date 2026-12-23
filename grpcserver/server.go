package grpcserver

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors"
	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors/logging"
	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors/protovalidate"
	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors/recovery"
	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors/selector"
	"github.com/thor0155/go-framework/grpcx"
	"github.com/thor0155/go-framework/metrics"
	"github.com/thor0155/go-framework/obj"
	"github.com/thor0155/go-framework/tracing"
	"github.com/thor0155/go-framework/utils"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"

	pv "buf.build/go/protovalidate"
)

// ServiceRegistry registers the application's services, as
// httpserver.RouterRegistry registers routes.
type ServiceRegistry interface {
	Register(s grpc.ServiceRegistrar)
}

type ServiceRegistries = []ServiceRegistry

// Interceptors are the application's own interceptors (e.g.
// grpcx.InternalTokenUnaryServerInterceptor), run after the defaults, just
// before the handler. Provide an empty value when there are none.
type Interceptors struct {
	Unary  []grpc.UnaryServerInterceptor
	Stream []grpc.StreamServerInterceptor
}

type GrpcServer struct {
	server    *grpc.Server
	health    *health.Server
	logger    *zap.Logger
	addr      string
	isRunning bool
	name      string
}

var _ obj.Server = (*GrpcServer)(nil)

// New builds the server. Each call gets a server span first, from tr
// (package tracing; when tracing is active, and not for health checks; nil
// means tracing.Disabled), which continues the caller's trace.
// Interceptors, outermost first: metrics when m is
// not nil (calls, codes and handling time per method, package metrics;
// health checks included), logging (one line
// per call when it ends, with the trace_id; health checks skipped), panic recovery
// (codes.Internal), errors to statuses (grpcx.ToStatusError; internal errors
// logged), protovalidate (codes.InvalidArgument for a request that breaks
// its rules), then the application's.
func New(cfg *GrpcServerConfig, registries ServiceRegistries, own Interceptors, m *metrics.Registry,
	tr tracing.GRPCServerBinder, logger *zap.Logger) (*GrpcServer, error) {
	if tr == nil {
		tr = tracing.Disabled()
	}
	name := "grpc"
	log := logger.Named(name)
	validator, err := pv.New()
	if err != nil {
		return nil, errors.Wrap(err, "protovalidate")
	}
	notHealth := selector.MatchFunc(func(_ context.Context, c interceptors.CallMeta) bool {
		return c.Service != healthpb.Health_ServiceDesc.ServiceName
	})
	logOpts := []logging.Option{
		logging.WithLogOnEvents(logging.FinishCall),
		logging.WithFieldsFromContext(func(ctx context.Context) logging.Fields {
			if id := tracing.TraceID(ctx); id != "" {
				return logging.Fields{tracing.TraceIDKey, id}
			}
			return nil
		}),
	}
	recoverOpts := []recovery.Option{recovery.WithRecoveryHandlerContext(func(ctx context.Context, p any) error {
		log.Error("panic", append(tracing.LogFields(ctx), zap.Any("panic", p), zap.Stack("stack"))...)
		return status.Error(codes.Internal, "internal error")
	})}

	var unary []grpc.UnaryServerInterceptor
	var stream []grpc.StreamServerInterceptor
	if m != nil {
		unary = append(unary, m.GRPCServer().UnaryServerInterceptor())
		stream = append(stream, m.GRPCServer().StreamServerInterceptor())
	}
	unary = append(unary,
		selector.UnaryServerInterceptor(logging.UnaryServerInterceptor(zapLogger(log), logOpts...), notHealth),
		recovery.UnaryServerInterceptor(recoverOpts...),
		grpcx.ErrorUnaryServerInterceptor(log),
		protovalidate.UnaryServerInterceptor(validator),
	)
	unary = append(unary, own.Unary...)
	stream = append(stream,
		selector.StreamServerInterceptor(logging.StreamServerInterceptor(zapLogger(log), logOpts...), notHealth),
		recovery.StreamServerInterceptor(recoverOpts...),
		grpcx.ErrorStreamServerInterceptor(log),
		protovalidate.StreamServerInterceptor(validator),
	)
	stream = append(stream, own.Stream...)

	age := cfg.MaxConnectionAge
	if age == 0 {
		age = 30 * time.Minute
	}
	grace := cfg.MaxConnectionAgeGrace
	if grace == 0 {
		grace = 30 * time.Second
	}
	opts := []grpc.ServerOption{
		tr.GRPCServerOption(isHealthCheck),
		grpc.ChainUnaryInterceptor(unary...),
		grpc.ChainStreamInterceptor(stream...),
		grpc.KeepaliveParams(keepalive.ServerParameters{MaxConnectionAge: age, MaxConnectionAgeGrace: grace}),
		// clients may ping every 10s, even without calls, without being cut off
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 10 * time.Second, PermitWithoutStream: true}),
	}
	if cfg.MaxRecvMsgSize > 0 {
		opts = append(opts, grpc.MaxRecvMsgSize(cfg.MaxRecvMsgSize))
	}

	s := &GrpcServer{
		server: grpc.NewServer(opts...),
		health: health.NewServer(),
		logger: log,
		addr:   fmt.Sprintf("%s:%d", cfg.Host, cfg.Port),
		name:   name,
	}
	healthpb.RegisterHealthServer(s.server, s.health)
	if cfg.Reflection {
		reflection.Register(s.server)
	}
	for _, r := range registries {
		r.Register(s.server)
	}
	if m != nil {
		// every method at zero, so a rate is there before the first call
		m.GRPCServer().InitializeMetrics(s.server)
	}
	log.Info("server configured", utils.ObjectToZapFields(cfg)...)
	return s, nil
}

// Server is the underlying *grpc.Server, e.g. for tests that serve it on a
// listener of their own.
func (s *GrpcServer) Server() *grpc.Server { return s.server }

func (s *GrpcServer) IsRunning() bool { return s.isRunning }

// Start implements obj.Runner: it serves until Close.
func (s *GrpcServer) Start() {
	lis, err := net.Listen("tcp", s.addr)
	if err != nil {
		s.logger.Error("server stopped", zap.Error(err))
		return
	}
	s.logger.Info("server started", zap.String("addr", s.addr))
	s.isRunning = true
	if err := s.server.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		s.logger.Error("server stopped", zap.Error(err))
	}
	s.isRunning = false
}

// Close implements obj.Closeable: health checks answer NOT_SERVING, calls in
// flight finish, and the server stops; when ctx ends first, the remaining
// calls are cut off.
func (s *GrpcServer) Close(ctx context.Context) error {
	s.logger.Info("server shutting down")
	s.health.Shutdown()
	done := make(chan struct{})
	go func() {
		s.server.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		s.server.Stop()
		<-done
	}
	s.isRunning = false
	return nil
}

func (s *GrpcServer) Name() string { return s.name }

// zapLogger adapts zap to the middleware's logging.Logger.
func zapLogger(l *zap.Logger) logging.Logger {
	return logging.LoggerFunc(func(_ context.Context, lvl logging.Level, msg string, fields ...any) {
		f := make([]zap.Field, 0, len(fields)/2)
		for i := 0; i+1 < len(fields); i += 2 {
			key, _ := fields[i].(string)
			f = append(f, zap.Any(key, fields[i+1]))
		}
		switch lvl {
		case logging.LevelDebug:
			l.Debug(msg, f...)
		case logging.LevelInfo:
			l.Info(msg, f...)
		case logging.LevelWarn:
			l.Warn(msg, f...)
		default:
			l.Error(msg, f...)
		}
	})
}

// isHealthCheck tells the health service's calls, which get no span.
func isHealthCheck(info *stats.RPCTagInfo) bool {
	return strings.HasPrefix(info.FullMethodName, "/"+healthpb.Health_ServiceDesc.ServiceName+"/")
}
