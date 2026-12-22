# errorx: error codes on errors

[繁體中文](README.zh-TW.md)

`errorx` attaches a string code to an error. Business code returns errors with codes and never thinks about transports. [httpx](../httpx/README.md) maps a code to an HTTP status, and [grpcx](../grpcx/README.md) maps it to a gRPC status. Clients branch on the code, never on the message.

## Making errors

```go
// a generic one, as it is
return errorx.NotFoundError

// a code with a message the client may read
return errorx.Errorf(errorx.ErrorCodeConflict, "email already registered")

// a code on an error from elsewhere, keeping it (and its stack) for the log
return errorx.WithCode(err, errorx.ErrorCodeNotFound)
```

An application's own codes are plain constants. Map each one once, at startup, to a status per transport:

```go
const CodeInsufficientBalance errorx.ErrorCode = "InsufficientBalance"

func init() {
	httpx.RegisterStatus(CodeInsufficientBalance, http.StatusConflict)
	grpcx.RegisterCode(CodeInsufficientBalance, codes.FailedPrecondition)
}
```

## Reading the code

`errorx.GetCode(err)` finds the code anywhere in a chain of wrapped errors (`errors.As`). An error with no code is `Failure`, which the transports treat as internal: the client gets a 500 or `Internal` with "internal error", and the real error goes only to the log.

```go
if errorx.GetCode(err) == CodeInsufficientBalance { ... }
```

## The generic codes

| Code | Variable | HTTP | gRPC |
|---|---|---|---|
| `Failure` | `FailureError` | 500 | `Internal` |
| `InvalidRequest` | `InvalidRequestError` | 400 | `InvalidArgument` |
| `Unauthorized` | `UnauthorizedError` | 401 | `Unauthenticated` |
| `TokenExpired` | `TokenExpiredError` | 401 | `Unauthenticated` |
| `InvalidToken` | `InvalidTokenError` | 401 | `Unauthenticated` |
| `Forbidden` | `ForbiddenError` | 403 | `PermissionDenied` |
| `NotFound` | `NotFoundError` | 404 | `NotFound` |
| `Conflict` | `ConflictError` | 409 | `FailedPrecondition` |
| `TooManyRequests` | `TooManyRequestsError` | 429 | `ResourceExhausted` |

## The message is shown

The message of a coded error reaches the client. Write it for the client: what went wrong, never a query, a secret or an internal detail. To keep a detail for the log only, wrap an error that carries it with `WithCode`: the client sees the wrapped error's message, so give it a client-safe message first, or use `Errorf` and log the detail yourself.

## API

| Name | Use |
|---|---|
| `ErrorCode` | A code: a string |
| `CodeError` | An error with `Code()` |
| `Errorf(code, msg)` | A new error with a code and a client-safe message |
| `NewCodeError(code, msg)` | The same, for package-level error values |
| `WithCode(err, code)` | A code on an existing error |
| `GetCode(err)` | The code in a chain, or `Failure` |
