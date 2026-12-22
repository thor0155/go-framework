# metrics: Prometheus metrics of a service's calls

[繁體中文](README.zh-TW.md)

`metrics` counts and times the calls a service handles and makes, and serves the numbers for Prometheus to read. A service built on `grpcserver`, `grpcx` and `httpserver` gets them without code of its own.

It is not one endpoint per protocol. Recording happens in three places, one per kind of call, and reading happens in one: `GET /metrics` on the service's HTTP server, which returns every metric of the process at once.

```mermaid
flowchart LR
    subgraph process["one service process"]
        GS["grpcserver<br/>(interceptor)"] -->|records| R[("default registry")]
        GC["grpcx.Dial<br/>(client interceptor)"] -->|records| R
        HS["httpserver<br/>(gin middleware)"] -->|records| R
        GO["Go runtime, process"] -->|records| R
        R --> M["GET /metrics<br/>on the HTTP server"]
    end
    P["Prometheus"] -->|scrapes every few seconds| M
    G["Grafana"] -->|PromQL| P
```

## What is recorded where

| Where | What it sees | Metrics |
|---|---|---|
| `grpcserver` | Each call the service answers on its internal gRPC API | `grpc_server_*` |
| `grpcx.Dial` | Each call the service makes to another service's gRPC API | `grpc_client_*` |
| `httpserver` | Each request to the service's HTTP API | `http_requests_total`, `http_request_duration_seconds` |
| the default registry | The Go runtime and the process | `go_*`, `process_*` |

The metrics are not the same under different names: gRPC and HTTP report different things.

### gRPC (server and client)

From [go-grpc-middleware's Prometheus provider](https://github.com/grpc-ecosystem/go-grpc-middleware/tree/main/providers/prometheus). These are the community's standard names, so ready-made dashboards work with them. Clients have the same metrics, with `grpc_client_` in place of `grpc_server_`.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `grpc_server_started_total` | counter | `grpc_type`, `grpc_service`, `grpc_method` | Calls started |
| `grpc_server_handled_total` | counter | the same, and `grpc_code` | Calls finished, by status code (`OK`, `NotFound`, `Internal`, …) |
| `grpc_server_handling_seconds` | histogram | `grpc_type`, `grpc_service`, `grpc_method` | Time from the call's start to its end |
| `grpc_server_msg_received_total` | counter | `grpc_type`, `grpc_service`, `grpc_method` | Messages received (more than one only for streams) |
| `grpc_server_msg_sent_total` | counter | the same | Messages sent |

- `grpc_type` is `unary`, `client_stream`, `server_stream` or `bidi_stream`.
- `grpc_service` is the full service name (`platform.v1.WalletService`) and `grpc_method` the method (`Debit`).
- The server counts every method at zero from the start, so a rate or an alert has a series before the first call.
- The server's interceptor is outermost: a panic the recovery turns into `Internal` counts as `Internal`.
- The client's interceptor is innermost: it records the code the server answered, before `grpcx` turns it into an error (`Refused` or an unknown outcome). A call that times out counts as `DeadlineExceeded`.
- Calls to the gRPC health service are counted too (only the log skips them). A gRPC probe calling it every few seconds shows up as `grpc.health.v1.Health`.

### HTTP

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `http_requests_total` | counter | `method`, `route`, `code` | Requests handled, by status code (`200`, `404`, `500`, …) |
| `http_request_duration_seconds` | histogram | `method`, `route` | Time to handle a request |

- `route` is gin's route pattern, such as `/members/:id`. Every member's ID adds to the same series, not one series per ID.
- A path no route matches has the route `unmatched`, and a method other than GET, HEAD, POST, PUT, PATCH, DELETE or OPTIONS is `OTHER`. A scanner probing random paths or inventing methods therefore adds no series.
- The middleware is outermost: a request whose panic was recovered counts as `500`.
- A WebSocket upgrade is counted, but its time is not recorded, since the request lasts as long as the connection.
- The probes (`/healthz`, `/readyz`, `/livez`) and `/metrics` itself are neither counted nor logged: they arrive every few seconds.

### Go runtime and process

These come with the Prometheus client's default registry: `go_goroutines`, `go_memstats_*`, `go_gc_duration_seconds`, `process_cpu_seconds_total`, `process_resident_memory_bytes`, `process_open_fds`, and others.

## Reading them

`httpserver` serves `/metrics` on the port of the service's HTTP API, in the Prometheus text format:

```text
$ curl -s localhost:8080/metrics | grep -E '^(grpc_server_handled_total|http_requests_total)'
grpc_server_handled_total{grpc_code="OK",grpc_method="Debit",grpc_service="platform.v1.WalletService",grpc_type="unary"} 42
grpc_server_handled_total{grpc_code="FailedPrecondition",grpc_method="Debit",grpc_service="platform.v1.WalletService",grpc_type="unary"} 3
http_requests_total{code="200",method="GET",route="/members/:id"} 17
```

The numbers are totals since the process started. Prometheus reads them every few seconds, and rates and percentiles are computed from them in PromQL. Prometheus adds the job, pod and namespace labels itself, so the service's name is not a label here.

`/metrics` is on the same port as the public API. Do not route it from outside: route only the API's paths, as slot_demo's Gateway routes only `/api/...`.

## Example queries

```promql
# gRPC calls a second, by method
sum by (grpc_service, grpc_method) (rate(grpc_server_handled_total[5m]))

# share of gRPC calls failing on the server's side (codes meaning a bug or an outage)
sum(rate(grpc_server_handled_total{grpc_code=~"Internal|Unknown|Unavailable|DeadlineExceeded"}[5m]))
  / sum(rate(grpc_server_handled_total[5m]))

# 95th percentile of a method's time
histogram_quantile(0.95, sum by (le) (rate(grpc_server_handling_seconds_bucket{grpc_method="Debit"}[5m])))

# HTTP 5xx a second, by route
sum by (route) (rate(http_requests_total{code=~"5.."}[5m]))
```

A refusal such as `NotFound` or `FailedPrecondition` (insufficient balance) is an answer, not a fault. Leave it out of error rates and alerts.

## Outside the framework's servers

The collectors are registered once in the process, however many servers or clients it builds, so tests may build several.

| Need | Use |
|---|---|
| Serve the metrics on a mux of your own | `mux.Handle(metrics.Path, metrics.Handler())` |
| Count a gin engine of your own | `engine.Use(metrics.Gin("/healthz"))`, with the paths to skip |
| Count a gRPC client not made by `grpcx.Dial` | `grpc.WithChainUnaryInterceptor(metrics.GRPCClient().UnaryClientInterceptor())` |
| A metric of your own (bets placed, say) | Register it with `prometheus.MustRegister`: it is served at the same `/metrics` |

## Not covered

- The messages of `realtime` (WebSocket and WebTransport), NATS, `outbox`, and database queries.
- A process without an HTTP server, such as a `cmder` command: it records nothing anyone reads.
