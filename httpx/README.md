# httpx: HTTP API conventions for gin

[繁體中文](README.zh-TW.md)

`httpx` is how the framework's JSON APIs look on both ends:

- one response envelope;
- error codes mapped to statuses;
- a handler adapter that returns errors;
- auth and internal-token middleware;
- parameters and pages;
- Redis rate limits;
- `Client`, which calls another service's API of the same shape.

[httpserver](../httpserver/README.md) runs the engine. The error codes come from `errorx`.

## The envelope

| Answer | Body |
|---|---|
| Success | `{"data": ...}` |
| A page of a list | `{"data": [...], "page": {"page": 1, "size": 20, "total": 57}}` |
| An error | `{"error": {"code": "NotFound", "message": "member not found", "request_id": "..."}}` |

Clients branch on `error.code`. `request_id` is the request's `X-Request-ID`, to find its line in the log.

## Handlers

`Handle` adapts a handler that returns an error. The handler writes its answer with `OK`, `Status` or `List`, or returns an error, which `Error` writes:

```go
func (h *Members) Register(r *gin.RouterGroup) {
	g := r.Group("/api/admin/v1", httpx.RequireAuth(h.verifier))
	g.GET("/members/:id", httpx.Handle(h.get))
	g.GET("/members", httpx.Handle(h.list))
}

func (h *Members) get(c *gin.Context) error {
	id, err := httpx.PathUint64(c, "id") // InvalidRequest if not a number
	if err != nil {
		return err
	}
	m, err := h.svc.Get(c.Request.Context(), id)
	if err != nil {
		return err // NotFound → 404, no code → 500
	}
	httpx.OK(c, m)
	return nil
}

type listQuery struct {
	httpx.PageQuery        // ?page=1&size=20
	Status string `form:"status" binding:"omitempty,oneof=active banned"`
}

func (h *Members) list(c *gin.Context) error {
	var q listQuery
	if err := httpx.BindQuery(c, &q); err != nil {
		return err // InvalidRequest, "invalid field Status (oneof)"
	}
	q.Normalize() // page >= 1, size 1..100, 20 by default
	items, total, err := h.svc.List(c.Request.Context(), q.Status, q.Offset(), q.Size)
	if err != nil {
		return err
	}
	httpx.List(c, items, httpx.Page{Page: q.Page, Size: q.Size, Total: total})
	return nil
}
```

## Errors to statuses

`Error(c, err)` writes the error envelope with the status of the error's code:

| Code | Status |
|---|---|
| `InvalidRequest` (and failed `binding` validation) | 400 |
| `Unauthorized`, `TokenExpired`, `InvalidToken` | 401 |
| `Forbidden` | 403 |
| `NotFound` | 404 |
| `Conflict` | 409 |
| `TooManyRequests` | 429 |
| an application's code, after `RegisterStatus(code, status)` | that status |
| no code, or a code never registered | 500, `Failure`, "internal error"; the error goes to the request log with its stack |

Call `RegisterStatus` from an `init` function only: the map is not guarded for concurrent use. A handler that writes a body of its own (a payment provider's callback, say) gets the status and code with `StatusOf(c, err)`.

## Auth

| Middleware | Guards | Refuses with |
|---|---|---|
| `RequireAuth(verifier)` | Routes for signed-in users: the `Authorization: Bearer <access token>` header, verified by `authx` | 401 (`Unauthorized`, `TokenExpired`, `InvalidToken`) |
| `RequireInternalToken(token)` | HTTP routes other services call: the `X-Internal-Token` header, compared in constant time. An empty configured token refuses every request | 403 (`Forbidden`) |

After `RequireAuth`, `Claims(c)` is the token's claims and `SubjectID(c)` its subject as a number. An auth middleware of your own stores verified claims with `SetClaims`.

## Rate limits

`RateLimiter` counts requests in Redis in fixed windows, shared by every replica:

```go
limiter := httpx.NewRateLimiter(rdb.Client, "rl:") // rdb is a db.RedisDB: its client is read at each call, once connected
login := httpx.Limit{Max: 10, Window: time.Minute}

r.POST("/login", limiter.ByIP("login", login), httpx.Handle(h.login))
r.POST("/me/transfer", httpx.RequireAuth(v), limiter.BySubject("transfer", httpx.Limit{Max: 30, Window: time.Minute}), httpx.Handle(h.transfer))

// in code, keyed by anything
if err := limiter.Allow(ctx, "reset-mail", email, httpx.Limit{Max: 3, Window: time.Hour}); err != nil {
	return err // TooManyRequests → 429
}
```

| Method | Counts per |
|---|---|
| `ByIP(scope, limit)` | The client IP (`c.ClientIP()`): set `trustedProxies` in [httpserver](../httpserver/README.md), or a client could fake it |
| `BySubject(scope, limit)` | The signed-in subject; runs after `RequireAuth` (no claims: 401) |
| `Allow(ctx, scope, key, limit)` | Any key the code chooses |
| `Scaled(n)` | The same counters with every `Max` times `n`, to relax limits in local runs and tests |

- A window starts at a multiple of its length, so a client can make up to twice `Max` across a boundary.
- When Redis fails, the request fails (500) rather than going through unlimited.

## Client

`Client` calls another service's API that uses this envelope:

```go
platform := httpx.NewClient("http://platform:8080/api/platform/v1", 5*time.Second,
	httpx.WithInternalToken(token))

var out Balance
err := platform.Do(ctx, http.MethodPost, "/wallets/debit", DebitRequest{...}, &out)
```

| Answer | Error from `Do` | Meaning |
|---|---|---|
| 2xx | nil; `data` decoded into `out` | Done |
| 4xx | `*httpx.Refused{Status, Code, Message}` | The server did not apply the call; retrying gets the same answer |
| network error, timeout, 5xx | a wrapped error | **Unknown outcome**: the call may have been applied. Retry it with the same idempotency key, or check and compensate |

```go
if r, ok := httpx.AsRefused(err); ok && r.Code == "InsufficientBalance" { ... }
```

Options: `WithInternalToken(token)`, `WithHeader(key, value)`, `WithHTTPClient(h)` for a transport of your own (its `Timeout` replaces the one given to `NewClient`), and `WithTracing(tr)`. Answers are read up to a size limit.

With `WithTracing(tr)` (a `tracing.HTTPClientBinder`), each call is a client span named `<METHOD> <URL path>`, and sends its context in the `traceparent` header, so the server's span joins the caller's trace ([tracing](../tracing/README.md)). A client given with `WithHTTPClient` is used through a copy that does the same.

## API

| Name | Use |
|---|---|
| `Handle` | A handler returning an error, as a `gin.HandlerFunc` |
| `OK`, `Status`, `List`, `Error` | Write the envelope |
| `StatusOf` | The status and code of an error, for a body of your own |
| `RegisterStatus` | An application's code to a status |
| `Bind`, `BindQuery` | Decode and validate the JSON body or the query |
| `PathUint64` | A numeric path parameter |
| `PageQuery`, `Page` | Paging: `?page=&size=`, `Normalize`, `Offset` |
| `RequireAuth`, `SetClaims`, `Claims`, `SubjectID` | Signed-in users |
| `RequireInternalToken`, `InternalTokenHeader` | Service-to-service HTTP routes |
| `RateLimiter`, `Limit` | Rate limits |
| `Client`, `NewClient`, `ClientOption`, `Refused`, `AsRefused` | Calling another service |
