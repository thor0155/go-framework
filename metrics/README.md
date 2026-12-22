# metrics: Prometheus metrics of a service's calls

[繁體中文](README.zh-TW.md)

`metrics` counts and times the calls a service handles and makes, and serves the numbers for Prometheus to read. A service built on `grpcserver`, `grpcx` and `httpserver` gets them by adding one object, the `Registry`, and can add metrics of its own to it.

It is not one endpoint per protocol. Recording happens in several places, one per kind of call, all into the process's one `Registry`, and reading happens in one: `GET /metrics` on the service's HTTP server, which returns every metric of the `Registry` at once.

```mermaid
flowchart LR
    subgraph process["one service process"]
        subgraph calls["on every call"]
            GS["grpcserver<br/>(interceptor)"]
            GC["grpcx.Dial + WithMetrics<br/>(client interceptor)"]
            HS["httpserver<br/>(gin middleware)"]
            APP["the application's code<br/>(metrics from Factory)"]
        end
        R[("metrics.Registry")]
        H["GET /metrics<br/>(Handler, on the HTTP server)"]
        subgraph live["read at scrape time"]
            GO["Go runtime, process<br/>collectors"]
            FN["function metrics,<br/>own Collectors"]
        end
        GS & GC & HS & APP -->|"add to counters"| R
        H -->|Gather| R
        R -->|"ask for current values"| GO & FN
    end
    P["Prometheus"] -->|"GET every few seconds"| H
    G["Grafana"] -->|"PromQL query"| P
```

Arrows point from the caller to the called. Counters and histograms are updated as calls happen and only read on a scrape. The Go runtime, the process, function metrics and collectors of your own hold nothing: the scrape asks them for their values then.

## Setup

`Registry` is one object per process. `metrics.New()` makes it with the framework's collectors and the Go runtime and process collectors, in a Prometheus registry of its own (not Prometheus's global default one, so two Registries in tests never share or clash).

With wire, add `metrics.ProvideSet` next to the servers' sets: `httpserver.NewGinRouter` and `grpcserver.New` take the `*metrics.Registry` (nil turns the metrics off: no recording, no `/metrics`).

```go
wire.Build(
	metrics.ProvideSet,    // *metrics.Registry
	httpserver.ProvideSet, // records HTTP requests, serves /metrics
	grpcserver.ProvideSet, // records the gRPC calls it answers
	...
)
```

A gRPC client records its calls when given `grpcx.WithMetrics`:

```go
func ProvidePlatformConn(cfg *Config, m *metrics.Registry) (*grpcx.ClientConn, error) {
	return grpcx.Dial("platform", cfg.PlatformAddr, cfg.Timeout,
		grpcx.WithInternalToken(cfg.Token), grpcx.WithMetrics(m))
}
```

| Method | Use |
|---|---|
| `GRPCServer()` | The gRPC server's metrics and interceptors (`grpcserver` uses them) |
| `GRPCClient()` | The gRPC clients' metrics and interceptors (`grpcx.WithMetrics` uses them) |
| `Gin(skip...)` | The HTTP middleware (`httpserver` uses it); `/metrics` is always skipped, `skip` adds paths such as health checks |
| `Handler()` | The `net/http` handler serving every metric (`httpserver` serves it at `metrics.Path`) |
| `Factory()` | Makes metrics already registered ([below](#adding-metrics-of-your-own)) |
| `Register(...)`, `MustRegister(...)` | Adds collectors |
| `Registerer()` | For libraries that register their own collectors |
| `Gatherer()` | Reads the metrics as Prometheus does, for tests |

## What is recorded where

| Where | What it sees | Metrics |
|---|---|---|
| `grpcserver` | Each call the service answers on its internal gRPC API | `grpc_server_*` |
| `grpcx.Dial` with `grpcx.WithMetrics` | Each call the service makes to another service's gRPC API | `grpc_client_*` |
| `httpserver` | Each request to the service's HTTP API | `http_requests_total`, `http_request_duration_seconds` |
| `metrics.New` | The Go runtime and the process | `go_*`, `process_*` |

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
| `http_requests_started_total` | counter | `method`, `route` | Requests started |
| `http_requests_total` | counter | `method`, `route`, `code` | Requests finished, by status code (`200`, `404`, `500`, …) |
| `http_request_duration_seconds` | histogram | `method`, `route` | Time to handle a request |
| `http_request_size_bytes` | histogram | `method`, `route` | Size of the request's body (requests of unknown length, sent in chunks, not included) |
| `http_response_size_bytes` | histogram | `method`, `route` | Size of the response's body |

- `route` is gin's route pattern, such as `/members/:id`. Every member's ID adds to the same series, not one series per ID.
- A path no route matches has the route `unmatched`, and a method other than GET, HEAD, POST, PUT, PATCH, DELETE or OPTIONS is `OTHER`. A scanner probing random paths or inventing methods therefore adds no series.
- The middleware is outermost: a request whose panic was recovered counts as `500`.
- A WebSocket upgrade is counted as started when it arrives and as finished when its connection ends, so it is in progress all the while. Its time and response size are not recorded: they are those of the whole connection.
- `/metrics` itself is never counted: `Gin` always skips it. `httpserver` also skips the probes (`/healthz`, `/readyz`, `/livez`), and logs neither: they arrive every few seconds.

### gRPC and HTTP side by side

The two sets do not match name for name. What answers the same question:

| Question | gRPC | HTTP |
|---|---|---|
| How many calls finished, by result | `grpc_server_handled_total{grpc_code}` | `http_requests_total{code}` |
| How long they took | `grpc_server_handling_seconds` (histogram) | `http_request_duration_seconds` (histogram) |
| How many started | `grpc_server_started_total` | `http_requests_started_total` |
| How many are in progress | `grpc_server_started_total - grpc_server_handled_total` | `http_requests_started_total - http_requests_total` (open WebSockets included) |
| How much went each way | `grpc_server_msg_received_total`, `grpc_server_msg_sent_total`: messages, more than one only on a stream | `http_request_size_bytes`, `http_response_size_bytes`: bytes, as a request is one message each way |
| Which call | `grpc_service` + `grpc_method` | `route` + `method` |
| Its result | `grpc_code` | `code` |
| Unary or stream | `grpc_type` | none |
| A refusal (the caller's mistake or a business rule) | `InvalidArgument`, `NotFound`, `FailedPrecondition`, `PermissionDenied`, … | `4xx` |
| A fault (a bug or an outage) | `Internal`, `Unknown`, `Unavailable`, `DeadlineExceeded` | `5xx` |

- The started counters go up when a call starts, the finished ones (`grpc_server_handled_total`, `http_requests_total`) when it ends, with its code. In progress, by call:
  `sum by (method, route) (http_requests_started_total) - sum by (method, route) (http_requests_total)`.
- A histogram also counts: `…_seconds_count` is the number of calls timed, `…_seconds_sum` their total time. Neither histogram has the code label, so count results with the counters. `http_request_duration_seconds_count` is lower than `http_requests_total` by the WebSocket upgrades, which are not timed.
- Both are measured outermost, from the call's arrival to its answer, logging and recovery included.

### Go runtime and process

`metrics.New` adds the Prometheus client's Go and process collectors: `go_goroutines`, `go_memstats_*`, `go_gc_duration_seconds`, `process_cpu_seconds_total`, `process_resident_memory_bytes`, `process_open_fds`, and others.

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

## Adding metrics of your own

Every way ends in the `Registry`, and whatever is added is served at the same `/metrics`. `prometheus.MustRegister` is not the only one, and not the one to use here: it registers in Prometheus's global registry, which this `Registry` does not serve.

| Way | When | Example |
|---|---|---|
| `Factory()` | A counter, gauge or histogram the code updates as things happen: the usual case | `m.Factory().NewCounterVec(opts, []string{"game"})` |
| `Register(c)` | A collector made elsewhere; returns an error on a clash (`prometheus.AlreadyRegisteredError` holds the one there first) | `m.Register(prometheus.NewCounter(opts))` |
| `MustRegister(c)` | The same at startup, where a clash is a bug: it panics | `m.MustRegister(c)` |
| A function metric | A value read only when Prometheus scrapes, such as a queue's length | `m.Register(prometheus.NewGaugeFunc(opts, func() float64 { return float64(q.Len()) }))` |
| Your own `prometheus.Collector` | Several values read at scrape time from one source: implement `Describe` and `Collect` | Prometheus's own `collectors.NewDBStatsCollector(sqlDB, "admin")`, the connection pool of `database/sql` |
| `Registerer()` | A library that registers its collectors when given a `prometheus.Registerer` | `somelib.Instrument(client, m.Registerer())` |

The object-oriented way to add a group of metrics is a struct of its collectors, made from the `Registry` and provided by wire, with methods in the domain's words, so the business code never sees Prometheus:

```go
// BetMetrics is the game's own metrics.
type BetMetrics struct {
	placed *prometheus.CounterVec
	won    *prometheus.CounterVec
}

func NewBetMetrics(m *metrics.Registry) *BetMetrics {
	f := m.Factory()
	return &BetMetrics{
		placed: f.NewCounterVec(prometheus.CounterOpts{Name: "slot_bets_total", Help: "Bets placed, by game."}, []string{"game"}),
		won:    f.NewCounterVec(prometheus.CounterOpts{Name: "slot_wins_total", Help: "Spins that won, by game."}, []string{"game"}),
	}
}

func (b *BetMetrics) Placed(game string) { b.placed.WithLabelValues(game).Inc() }
func (b *BetMetrics) Won(game string)    { b.won.WithLabelValues(game).Inc() }
```

A service that records bets takes `*BetMetrics` in its constructor; a test gives it `NewBetMetrics(metrics.New())` and reads the values with `Gatherer()`.

Keep label values few: a game code or a status, never a player ID, an order number or a free text. Each distinct value is a series Prometheus keeps.

Outside the framework's servers:

| Need | Use |
|---|---|
| Serve the metrics on a mux of your own | `mux.Handle(metrics.Path, m.Handler())` |
| Count a gin engine of your own | `engine.Use(m.Gin("/healthz"))`: the paths to skip besides `/metrics`, which is never counted |
| Count a gRPC client not made by `grpcx.Dial` | `grpc.WithChainUnaryInterceptor(m.GRPCClient().UnaryClientInterceptor())` |
| Count a client's streaming calls | `grpc.WithChainStreamInterceptor(m.GRPCClient().StreamClientInterceptor())` |

## Not covered

- The messages of `realtime` (WebSocket and WebTransport), NATS, `outbox`, and database queries.
- A process without an HTTP server, such as a `cmder` command: it records nothing anyone reads.
