# grpcserver: a gRPC server in the lifecycle

[繁體中文](README.zh-TW.md)

`grpcserver` runs a gRPC server as an `obj.Server`: the lifecycle starts it and, at shutdown, stops it gracefully. The server comes with the standard health service, a chain of default interceptors, and room for the application's services and interceptors. It is meant for service-to-service APIs; [grpcx](../grpcx/README.md) holds the conventions both ends share.

## Setup

```go
wire.Build(
	metrics.ProvideSet,    // *metrics.Registry (nil turns metrics off)
	grpcserver.ProvideSet, // config, then the server
	handler.ProvideSet,    // provides ServiceRegistries and Interceptors
	...
)
```

The application provides two values:

```go
// ServiceRegistries: every service the server answers.
func (h *Wallets) Register(s grpc.ServiceRegistrar) { walletv1.RegisterWalletServiceServer(s, h) }

func ProvideServiceRegistries(w *Wallets) grpcserver.ServiceRegistries {
	return grpcserver.ServiceRegistries{w}
}

// Interceptors: the application's own, run after the defaults. Provide an
// empty value when there are none.
func ProvideInterceptors(cfg *Config) grpcserver.Interceptors {
	return grpcserver.Interceptors{
		Unary:  []grpc.UnaryServerInterceptor{grpcx.InternalTokenUnaryServerInterceptor(cfg.InternalToken)},
		Stream: []grpc.StreamServerInterceptor{grpcx.InternalTokenStreamServerInterceptor(cfg.InternalToken)},
	}
}
```

Then add the `*grpcserver.GrpcServer` to the lifecycle's objects.

## Configuration

Read from `servers.grpc-server`:

```yaml
servers:
  grpc-server:
    host: ${GRPC_SERVER_HOST:}
    port: ${GRPC_SERVER_PORT:9090}
    reflection: ${GRPC_REFLECTION:false}
    maxRecvMsgSize: 0            # bytes; 0 keeps gRPC's 4 MiB
    maxConnectionAge: 30m        # 0 means 30m
    maxConnectionAgeGrace: 30s   # 0 means 30s
```

| Key | Default | Meaning |
|---|---|---|
| `host`, `port` | — | Where the server listens; an empty host is every interface. Set the port: 0 picks a random one |
| `reflection` | off | Serves the reflection service, for `grpcurl` and other tools. It describes every service, so leave it off where that matters |
| `maxRecvMsgSize` | 4 MiB | The largest message the server receives |
| `maxConnectionAge` | 30 minutes | Closes a client's connection after this long, so clients connect again and spread over the pods behind a Kubernetes Service (which balances connections, not calls) |
| `maxConnectionAgeGrace` | 30 seconds | The time calls in flight get to finish when a connection reaches its age |

Clients may ping every 10 seconds, even with no call in flight, without being cut off.

## The interceptors

Before them, each call gets a server span that continues the caller's trace ([tracing](../tracing/README.md), when it is on); health checks get none. Each call then goes through these, outermost first:

| Order | Interceptor | What it does |
|---|---|---|
| 1 | metrics | Counts and times the call by method and code ([metrics](../metrics/README.md)); left out when the Registry is nil |
| 2 | logging | One line when the call ends, with its method, code, time and the `trace_id` of a recorded trace; health checks are not logged |
| 3 | recovery | A panic is logged with its stack and answered with `Internal` ("internal error"); the server goes on serving |
| 4 | errors to statuses | `grpcx.ErrorUnaryServerInterceptor`: an error with a code registered for gRPC becomes its status, with the errorx code and the message; any other error is logged and answered with `Internal` ("internal error"), so the caller never sees its details |
| 5 | protovalidate | A request that breaks its [protovalidate](https://github.com/bufbuild/protovalidate) rules is answered with `InvalidArgument` before the handler runs |
| 6 | the application's | `Interceptors.Unary` and `Interceptors.Stream`, in their order |

A handler returns errors as an HTTP handler does:

```go
func (h *Wallets) Debit(ctx context.Context, req *walletv1.DebitRequest) (*walletv1.DebitResponse, error) {
	if balance < req.GetAmount() {
		return nil, errorx.Errorf(CodeInsufficientBalance, "balance too low") // FailedPrecondition, if registered so
	}
	...
}
```

## Health and shutdown

- The standard health service (`grpc.health.v1.Health`) answers `SERVING` while the server runs. The internal token interceptor lets it through, so Kubernetes' gRPC probes need no token.
- `Close` first makes the health service answer `NOT_SERVING`, then lets calls in flight finish (`GracefulStop`). If the lifecycle's shutdown context ends first, the remaining calls are cut off.
- `Server()` returns the underlying `*grpc.Server`, for tests that serve it on a listener of their own (`bufconn`, say).

## API

| Name | Use |
|---|---|
| `New(cfg, registries, interceptors, metrics, logger)` | Builds the server; `ProvideSet` calls it |
| `ProvideSet` | Wire set: `ProvideGrpcServerConfig` and `New` |
| `ServiceRegistry`, `ServiceRegistries` | What the application provides: its services |
| `Interceptors` | What the application provides: its own interceptors |
| `GrpcServerConfig` | The configuration above |
| `(*GrpcServer).Server()` | The `*grpc.Server`, for tests |

## In tests

```go
srv, err := grpcserver.New(&grpcserver.GrpcServerConfig{}, grpcserver.ServiceRegistries{h},
	grpcserver.Interceptors{}, nil, nil, zaptest.NewLogger(t))
lis := bufconn.Listen(1 << 20)
go func() { _ = srv.Server().Serve(lis) }()
t.Cleanup(srv.Server().Stop)
```
