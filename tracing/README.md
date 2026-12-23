# tracing: one request's path through the services

[繁體中文](README.zh-TW.md)

`tracing` sends a service's spans to an OpenTelemetry (OTLP) receiver such as Grafana Tempo. A span is one step of handling something, such as a request, a call, a statement or a publish, with its start, its duration and its result. The spans of one request, across every service it reaches, share a trace id and form its trace.

The framework's servers and clients make the spans: a service built on them only adds `tracing.ProvideSet` and its configuration. They record into the OpenTelemetry globals, which this package sets. Inactive, a service records nothing but still passes on the trace context it receives.

```mermaid
flowchart LR
    subgraph game["game"]
        WS["realtime<br/>SpinRequest"] --> GC["grpcx / httpx<br/>client span"]
        WS --> GDB["MySQL, Redis<br/>client spans"]
        WS --> GO["outbox.Add<br/>(keeps the trace context)"]
        GO -.->|"later"| GP["JetStreamHandler<br/>send &lt;topic&gt;"]
    end
    subgraph platform["platform"]
        PS["grpcserver / httpserver<br/>server span"] --> PDB["MySQL<br/>client spans"]
    end
    subgraph admin["admin"]
        AC["mq.StartConsume<br/>process &lt;topic&gt;"]
    end
    GC -->|"traceparent<br/>(gRPC metadata, HTTP header)"| PS
    GP -->|"traceparent<br/>(NATS header)"| AC
    game & platform & admin -->|"OTLP gRPC"| T[("Tempo")]
```

## Setup

With wire, add `tracing.ProvideSet` and its `Objects` to the lifecycle:

```go
wire.Build(
	tracing.ProvideSet, // *tracing.Tracing, tracing.Objects
	...
)

func provideObjects(..., tr tracing.Objects) obj.Objects { ... append(results, tr...) ... }
```

`tracing.New` sets the propagator (W3C Trace Context and Baggage) when it is built, whatever the configuration. `Init` (phase 2, before the databases and queues) sets the tracer provider; `Close` (after them) sends the spans still buffered. A service that does not build it records nothing and passes nothing on.

## Configuration

Under `components.tracing`:

```yaml
components:
  tracing:
    active: ${TRACING_ACTIVE:false}
    serviceName: game
    endpoint: ${TRACING_ENDPOINT:tempo.monitoring.svc:4317}
    insecure: true
    sampleRatio: ${TRACING_SAMPLE_RATIO:1}
```

| Key | Meaning |
|---|---|
| `active` | Record and send spans |
| `serviceName` | `service.name` of every span; required when active |
| `serviceVersion`, `environment` | `service.version`, `deployment.environment.name`; unset, the build's version and environment name (`config.GetBuildVersion`, `config.GetEnvName`, set with `-ldflags`) |
| `endpoint` | The OTLP gRPC receiver, `host:port`; required when active. The exporter connects when it first sends: a receiver that is down loses spans, never requests |
| `insecure` | Without TLS, inside the cluster network |
| `sampleRatio` | Share of new traces recorded, 0 to 1; 0 or unset means 1 |
| `exportTimeout` | Bound of one export; 10s when unset |

The `OTEL_RESOURCE_ATTRIBUTES` variable adds to the resource, for example the pod's name from the manifest: `k8s.pod.name=$(POD_NAME)`.

## What is traced where

| Where | Span | Name | Kind |
|---|---|---|---|
| `httpserver` | Each request, continuing the caller's `traceparent` header; not the probes or `/metrics` | The route: `GET /api/game/v1/games/:code` | server |
| `grpcserver` | Each call, continuing the caller's trace; not the health service | `platform.v1.WalletService/Debit` | server |
| `grpcx.Dial` | Each call; sends the trace in the metadata | the same | client |
| `httpx.Client` | Each call; sends the `traceparent` header | `POST /api/platform/v1/...` | client |
| `realtime` | Each message of a type named with `Router.Trace` | `realtime SpinRequest` | server |
| `db` (MySQL) | Each statement, transaction begin, commit and rollback, in gorm's `WithContext` context | `sql.conn.exec`, `sql.stmt.query`, `sql.conn.begin_tx`, `sql.tx.commit`, … | client |
| `db` (Redis) | Each command and pipeline | `get`, `set`, `pipeline …` | client |
| `outbox.JetStreamHandler` | Each publish of a message written in a trace | `send <topic>` | producer |
| `mq.StartConsume` | The handling of a JetStream message, a child of its publish | `process <subject>` | consumer |

Nothing a span records is a value:
- MySQL spans keep the SQL with `?`, never the arguments.
- Redis spans keep the command's name, never its keys or values.
- HTTP spans keep the route and the URL path, not the query string's values or the body.

### Sampling

`Sampler(ratio)` decides once per trace, where the trace starts:
- A span with a parent follows the parent's decision. A trace that arrives from another service is recorded in full, or not at all.
- A new trace is recorded at `ratio`.
- A new trace that would start with a client or producer span is never recorded. Such spans come from background work, such as an outbox worker polling its table or a presence heartbeat, and would bury the traces of requests and messages.

Background work that should be traced starts a span of its own (server, consumer or internal kind) and does its work in that context.

### Logs that link to traces

The lines the framework logs while handling a recorded trace carry `trace_id` (and, in the HTTP request log, `span_id`):
- `httpserver`'s request log;
- `grpcserver`'s call log, panic log and internal-error log;
- `realtime`'s handler errors.

`LogFields(ctx)` gives the same fields to the application's own lines:

```go
log.Warn("debit refused", append(tracing.LogFields(ctx), zap.String("user", id))...)
```

In Grafana, Loki's derived field turns `trace_id` into a link to the trace, and Tempo's "logs for this span" queries Loki for it.

## Messages across NATS

The outbox writes a message in the business transaction, and a worker publishes it later, outside the request. The trace goes along with the row:
- `outbox.Store.Add` stores the trace context of the transaction's context (`db.WithContext(ctx).Transaction(...)`) in the row's `headers` column. The column comes with schema version 2, `outbox.AddHeaders`; a table without it works as before, without traces.
- `outbox.JetStreamHandler` publishes the message in a producer span of that trace, and puts its context in the NATS header (`traceparent`).
- The consumer starts its span with `mq.StartConsume(ctx, msg)`, a child of the publish, and handles the message in its context:

```go
func (c *Consumer) handle(msg jetstream.Msg) {
	ctx, span := mq.StartConsume(c.ctx, msg)
	defer span.End()
	...
}
```

`mq.InjectTrace` and `mq.ExtractTrace` carry the context in the header of any other NATS message.

## In tests

`tracingtest.Recorder()` sets, once per test binary, a tracer provider that records the spans the production sampler keeps, and returns the recorder; `tracingtest.Ended(name)` returns the ended spans of a name. Once only: the packages' tracers keep the first provider set.

```go
func TestCallCarriesTheTrace(t *testing.T) {
	tracingtest.Recorder()
	...
	spans := tracingtest.Ended("POST /internal/v1/debit")
}
```

## API

| Name | Use |
|---|---|
| `ProvideSet` | wire: `ProvideConfig`, `New`, `ProvideObjects` |
| `Config`, `ProvideConfig` | The configuration at `components.tracing` |
| `New(cfg, logger)` | Sets the propagator; the lifecycle component |
| `Tracing.Init`, `Tracing.Close` | Sets the tracer provider; sends the last spans |
| `Sampler(ratio)` | The sampler `Init` uses |
| `LogFields(ctx)`, `TraceID(ctx)` | The `trace_id` and `span_id` of ctx's recorded span |
| `TraceIDKey`, `SpanIDKey` | `trace_id`, `span_id` |
| `tracingtest.Recorder`, `tracingtest.Ended` | Spans in tests |

## Not covered

- Metrics and logs over OTLP: metrics stay Prometheus's (package `metrics`), logs go to stdout.
- The handshake of a realtime session, sends to sessions, and the broker's messages between nodes.
- MongoDB.
