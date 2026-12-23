# httpserver: a gin HTTP server in the lifecycle

[繁體中文](README.zh-TW.md)

`httpserver` builds a gin engine with the framework's defaults and runs it as an `obj.Server`: the lifecycle starts it and, at shutdown, stops it gracefully. The application only registers routes. The response envelope, error mapping and auth middleware the routes use are in [httpx](../httpx/README.md).

## Setup

```go
wire.Build(
	metrics.ProvideSet,    // *metrics.Registry (nil turns metrics off)
	httpserver.ProvideSet, // config, gin engine, server
	handler.ProvideSet,    // provides RouterRegistries
	...
)
```

The application provides its routes as `httpserver.RouterRegistries`:

```go
type Hello struct{}

func (h *Hello) Register(r *gin.RouterGroup) {
	r.GET("/api/hello/v1/hello", httpx.Handle(h.hello))
}

func ProvideRouterRegistries(h *Hello) httpserver.RouterRegistries {
	return httpserver.RouterRegistries{h}
}
```

Then add the `*httpserver.HttpServer` to the lifecycle's objects.

## Configuration

Read from `servers.http-server`:

```yaml
servers:
  http-server:
    host: ${HTTP_SERVER_HOST:}
    port: ${HTTP_SERVER_PORT:8080}
    cors:
      enabled: ${HTTP_CORS_ENABLED:false}
      allowOrigins: ${HTTP_CORS_ALLOW_ORIGINS:}        # comma separated
      exposeHeaders: ${HTTP_CORS_EXPOSE_HEADERS:X-Request-Id}
      allowCredentials: ${HTTP_CORS_ALLOW_CREDENTIALS:false}
    trustedProxies: ${HTTP_TRUSTED_PROXIES:}           # comma separated IPs/CIDRs
```

| Key | Default | Meaning |
|---|---|---|
| `host`, `port` | — | Where the server listens; an empty host is every interface |
| `cors.enabled` | off | Adds the CORS middleware. Leave it off when the site and the API share an origin |
| `cors.allowOrigins` | every origin | The origins allowed. Empty allows all, which browsers refuse together with credentials: list them when `allowCredentials` is on |
| `cors.allowCredentials` | off | Lets browsers send cookies and read the response |
| `cors.exposeHeaders` | none | Response headers scripts may read, such as `X-Request-Id` |
| `trustedProxies` | none | The proxies allowed to set `X-Forwarded-For`. Empty trusts none, so `c.ClientIP()` is the TCP peer and cannot be faked by a header; per-IP rate limits and audit IPs rely on this. Behind a gateway, list the gateway's addresses (the pod CIDR on Kubernetes) |

The server's own timeouts: 10 s to read a request, 30 s to write the response, 120 s for an idle keep-alive connection.

## What every request goes through

| Order | Middleware | What it does |
|---|---|---|
| 1 | metrics | Counts, times and sizes the request by route ([metrics](../metrics/README.md)); the probes and `/metrics` are skipped; left out when the Registry is nil |
| 2 | tracing | A server span named after the route, continuing the caller's `traceparent` header ([tracing](../tracing/README.md), when it is on); the probes and `/metrics` are skipped |
| 3 | recovery | A panic becomes a `500`, and the server goes on serving |
| 4 | security headers | `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer` |
| 5 | request ID | Keeps the request's `X-Request-ID` or makes one, and sends it back |
| 6 | request log | One line per request (zap): method, path, status, latency, client IP, the request ID, the `trace_id` and `span_id` of a recorded trace, and the errors the handler added with `c.Error`; the probes and `/metrics` are not logged |
| 7 | recovery with log | A panic is logged with its stack |
| 8 | CORS | Only when `cors.enabled`; `Authorization` is an allowed header |
| 9 | the routes | The health endpoints, `/metrics`, then the application's |

## Built-in endpoints

| Path | Answer |
|---|---|
| `/healthz`, `/readyz`, `/livez` | `200` with `{"status": ...}`, for Kubernetes' probes. They answer as long as the process serves HTTP; they do not check databases or other services |
| `/metrics` | The Prometheus metrics, when the Registry is not nil ([metrics](../metrics/README.md)) |

These share the port of the public API. Behind a gateway, route only the API's paths (`/api/...`), so `/metrics` stays inside.

## Shutdown

`Close` calls `http.Server.Shutdown`: the server stops accepting, waits for requests in flight, and gives up when the lifecycle's shutdown context ends.

## API

| Name | Use |
|---|---|
| `ProvideSet` | Wire set: config, `NewGinRouter`, `ConvGinEngineToHandler`, `New` |
| `RouterRegistry`, `RouterRegistries` | What the application provides: its routes |
| `NewGinRouter(log, cfg, registries, metrics, tracing)` | The gin engine with the middleware above |
| `New(cfg, handler, log)` | The server around any `http.Handler` |
| `HttpServerConfig`, `CORS` | The configuration above |

In tests, build the engine and serve it with `httptest`, with no port:

```go
r := httpserver.NewGinRouter(zaptest.NewLogger(t), &httpserver.HttpServerConfig{}, httpserver.RouterRegistries{h}, nil, nil)
w := httptest.NewRecorder()
r.ServeHTTP(w, httptest.NewRequest("GET", "/api/hello/v1/hello", nil))
```
