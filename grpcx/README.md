# grpcx: gRPC conventions for both ends

[繁體中文](README.zh-TW.md)

`grpcx` holds what a gRPC server and its clients must agree on, matching what [httpx](../httpx/README.md) does for HTTP:

- errorx codes carried in a status, both ways;
- a split between refusals and unknown outcomes on the client;
- the internal token of service-to-service calls;
- `Dial`, a client connection with these conventions that closes with the lifecycle.

[grpcserver](../grpcserver/README.md) already installs the server side; a client uses `Dial`.

## Errors: from a handler to the caller

```mermaid
flowchart LR
    H["handler returns<br/>errorx.Errorf(code, msg)"] --> S["ToStatusError<br/>(server)"]
    S -->|"status + ErrorInfo{Reason: code}"| C["FromStatusError<br/>(client)"]
    C -->|"refusal"| R["*grpcx.Refused<br/>errorx.GetCode(err) == code"]
    C -->|"unknown outcome"| U["wrapped error<br/>(Internal, Unavailable, timeout…)"]
```

On the server, `ToStatusError` turns an error into a status:

| The handler returns | The caller gets |
|---|---|
| An error whose errorx code is registered for gRPC | That status, the error's message, and the errorx code in an `ErrorInfo` detail (domain `errorx`) |
| A gRPC status (for one, a `*Refused` from an upstream call, passed on) | The same status, unchanged |
| A context's error, wrapped or not (`ctx.Err()`: the call's deadline passed, or the caller went away) | `DeadlineExceeded` or `Canceled`, not logged: nothing went wrong in the server |
| Anything else | `Internal`, "internal error"; the error is logged on the server, never sent |

The generic codes are registered already. Register an application's own once, at startup:

```go
const CodeInsufficientBalance errorx.ErrorCode = "InsufficientBalance"

func init() { grpcx.RegisterCode(CodeInsufficientBalance, codes.FailedPrecondition) }
```

| errorx code | gRPC status |
|---|---|
| `InvalidRequest` | `InvalidArgument` |
| `Unauthorized`, `TokenExpired`, `InvalidToken` | `Unauthenticated` |
| `Forbidden` | `PermissionDenied` |
| `NotFound` | `NotFound` |
| `Conflict` | `FailedPrecondition` |
| `TooManyRequests` | `ResourceExhausted` |

On the client, `FromStatusError` (installed by `Dial`) sorts what comes back:

| Status | Error | Meaning |
|---|---|---|
| `InvalidArgument`, `OutOfRange`, `Unauthenticated`, `PermissionDenied`, `NotFound`, `AlreadyExists`, `FailedPrecondition`, `Aborted`, `ResourceExhausted`, `Unimplemented` | `*grpcx.Refused` | The server did not apply the call. `errorx.GetCode(err)` is the server's errorx code, or one derived from the status |
| Any other (`Internal`, `Unknown`, `Unavailable`, `DeadlineExceeded`, `Canceled`, …) | the status wrapped with the method's name | **Unknown outcome**: the call may have been applied. Retry it with the same idempotency key, or check and compensate |

```go
_, err := wallets.Debit(ctx, req)
if r, ok := grpcx.AsRefused(err); ok {
	// not applied: r.Status, r.ErrorCode, r.Message
	if errorx.GetCode(err) == CodeInsufficientBalance { ... }
} else if err != nil {
	// unknown outcome: retry idempotently or reconcile
}
```

A `*Refused` is a gRPC status itself, so a server that returns it passes the upstream refusal on to its own caller with the same code.

## The internal token

Service-to-service calls carry one shared secret, `authorization: Bearer <token>` in the metadata.

```go
// server (grpcserver.Interceptors)
grpcx.InternalTokenUnaryServerInterceptor(token)
grpcx.InternalTokenStreamServerInterceptor(token)

// client
grpcx.Dial("platform", addr, timeout, grpcx.WithInternalToken(token))
```

- The token is compared in constant time. A missing or wrong token is answered with `PermissionDenied` ("forbidden").
- An empty configured token rejects every call, so a missing secret fails closed.
- The health and reflection services need no token: probes and tools call them.
- The token travels in plaintext: keep the gRPC port inside the cluster.

## Dial

```go
cc, err := grpcx.Dial("platform", "dns:///platform:9090", 5*time.Second,
	grpcx.WithInternalToken(token), grpcx.WithMetrics(m))
wallets := walletv1.NewWalletServiceClient(cc)
```

`Dial(name, target, timeout, opts...)` returns a `*grpcx.ClientConn`, which embeds `*grpc.ClientConn` and is an `obj.Closeable` named `grpc-client-<name>`: add it to the lifecycle's objects and it closes at shutdown. It does not connect until the first call.

| Built in | What it does |
|---|---|
| Plaintext | No TLS: inside the cluster only |
| Round robin | With a `dns:///` target (a headless Service), calls are spread over every address |
| `TimeoutUnaryClientInterceptor(timeout)` | A unary call without a deadline gets `timeout`; one with a deadline keeps it |
| `ErrorUnaryClientInterceptor()` | `FromStatusError`, as above |
| Tracing | With tracing's `GRPCDialOption()` among opts: a client span per call, whose context goes to the server in the metadata ([tracing](../tracing/README.md)) |

Options given to `Dial` come after these, so they add to them:

| Option | What it does |
|---|---|
| `WithInternalToken(token)` | Sends the internal token with every call |
| `WithMetrics(m)` | Counts the unary calls in the [metrics](../metrics/README.md) Registry, with the server's own status code |
| any `grpc.DialOption` | For one, `grpc.WithContextDialer` in tests |

## API

| Name | Side | Use |
|---|---|---|
| `ToStatusError(err)` | server | An error to a status; `ok` is false for an internal error |
| `RegisterCode(code, status)` | server | Maps an application's errorx code to a status |
| `ErrorUnaryServerInterceptor`, `ErrorStreamServerInterceptor` | server | `ToStatusError` on every call, internal errors logged |
| `InternalTokenUnaryServerInterceptor`, `InternalTokenStreamServerInterceptor` | server | Require the internal token |
| `FromStatusError(method, err)` | client | A status to `*Refused` or an unknown outcome |
| `Refused`, `AsRefused(err)` | client | The refusal, and how to find it in an error |
| `Dial`, `ClientConn` | client | The connection |
| `WithInternalToken`, `WithMetrics` | client | Dial options |
| `TimeoutUnaryClientInterceptor`, `ErrorUnaryClientInterceptor` | client | Dial's interceptors, for a connection of your own |
| `AuthorizationKey`, `ErrorDomain` | both | The metadata key and the `ErrorInfo` domain |
