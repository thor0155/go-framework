# tracing: one request's path through the services

[繁體中文](README.zh-TW.md)

`tracing` sends a service's spans to an OpenTelemetry (OTLP) receiver such as Grafana Tempo. A span is one step of handling something, such as a request, a call, a statement or a publish, with its start, its duration and its result. The spans of one request, across every service it reaches, share a trace id and form its trace.

The framework's servers, clients and stores make the spans. Each takes from wire the small interface of `tracing` it needs (`tracing.SQLBinder`, `tracing.Messaging`, …), which the one `*tracing.Tracing` implements; nothing goes through the OpenTelemetry globals. A service built on them only adds `tracing.ProvideSet` and its configuration. Tracing is off by default: then every interface steps aside, and a service neither records spans nor passes a trace context on ([Off by default](#off-by-default)).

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
        AC["StartConsume<br/>process &lt;topic&gt;"]
    end
    GC -->|"traceparent<br/>(gRPC metadata, HTTP header)"| PS
    GP -->|"traceparent<br/>(NATS header)"| AC
    game & platform & admin -->|"OTLP gRPC"| T[("Tempo")]
```

## Setup

With wire, add `tracing.ProvideSet` and its `Objects` to the lifecycle:

```go
wire.Build(
	tracing.ProvideSet, // *tracing.Tracing, each interface bound to it, tracing.Objects
	...
)

func provideObjects(..., tr tracing.Objects) obj.Objects { ... append(results, tr...) ... }
```

`tracing.New` builds the tracer provider and its OTLP exporter, which connects only when it first sends, so the servers and clients wire builds next trace from the start. `Close` (phase 2, after the databases and queues) sends the spans still buffered.

### The interfaces

A component takes the least it needs; `*tracing.Tracing` implements them all, and `tracing.ProvideSet` binds each to it.

| Interface | Methods | Taken by |
|---|---|---|
| `Tracers` | `Tracer(name)` | `realtime.NewServer`, an application's own spans |
| `Propagator` | `Inject(ctx, carrier)`, `Extract(ctx, carrier)` | `outbox.NewStore`, `outbox.JetStreamHandler` |
| `Messaging` | `StartPublish(ctx, Message)`, `StartConsume(ctx, Message)` | `outbox.JetStreamHandler`, consumers |
| `SQLBinder` | `OpenSQL(connector, system)` | `db.NewMysqlDB`, `postgres.New` (`db/postgres`) |
| `RedisBinder` | `BindRedis(client)` | `db.NewRedisDB`, realtime's dedicated Redis |
| `HTTPServerBinder` | `GinMiddleware(skip)` | `httpserver.NewGinRouter` |
| `HTTPClientBinder` | `HTTPTransport(base)` | `httpx.WithTracing` |
| `GRPCServerBinder` | `GRPCServerOption(skip)` | `grpcserver.New` |
| `GRPCClientBinder` | `GRPCDialOption()` | `grpcx.Dial`'s options, from the application |
| `Provider` | all of the above | |

The clients an application makes itself take theirs as an option:

```go
cc, err := grpcx.Dial("platform", target, timeout, tr.GRPCDialOption()) // tr tracing.GRPCClientBinder
c := httpx.NewClient(baseURL, timeout, httpx.WithTracing(tr))           // tr tracing.HTTPClientBinder
```

A constructor given nil uses `tracing.Disabled()`, so tests that do not look at spans pass nil. A program that never traces, such as a migration command built on `db.ProvideSet`, adds `tracing.DisabledSet` instead of `tracing.ProvideSet`: every interface bound to an inactive `Tracing`, with no configuration read.

### Off by default

Inactive, the lifecycle never initializes the component, and every interface steps aside:

| Where | Off |
|---|---|
| `db` | `OpenSQL` opens the plain driver, without otelsql; `BindRedis` hooks nothing |
| `httpserver`, `grpcserver` | No middleware (`GinMiddleware` gives none), an empty server option |
| `httpx`, `grpcx` | The transport as it was, an empty dial option |
| `realtime`, `outbox`, consumers | No-op tracers and spans; nothing read from or written into headers and outbox rows |

So a service without a receiver pays nothing for tracing, and turning it on is a configuration change (`active: true`), with no rebuild.

## Configuration

Under `components.tracing`:

```yaml
components:
  tracing:
    active: ${TRACING_ACTIVE:false}
    serviceName: game
    endpoint: ${TRACING_ENDPOINT:tempo.monitoring.svc:4317}
    protocol: ${TRACING_PROTOCOL:grpc}
    insecure: true
    sampleRatio: ${TRACING_SAMPLE_RATIO:1}
```

| Key | Meaning |
|---|---|
| `active` | Trace: record and send spans, and pass the trace context on. False by default |
| `serviceName` | `service.name` of every span; required when active |
| `serviceVersion`, `environment` | `service.version`, `deployment.environment.name`; unset, the build's version and environment name (`config.GetBuildVersion`, `config.GetEnvName`, set with `-ldflags`) |
| `protocol` | `grpc` (OTLP/gRPC, the receiver's port 4317) or `http` (OTLP/HTTP with protobuf, port 4318, path `/v1/traces`); `grpc` when unset |
| `endpoint` | The OTLP receiver, `host:port`: Tempo, or a collector ([below](#tempo-or-a-collector)); required when active. The exporter connects when it first sends: a receiver that is down loses spans, never requests |
| `insecure` | Without TLS, inside the cluster network |
| `sampleRatio` | Share of new traces recorded, 0 to 1; 0 or unset means 1 |
| `exportTimeout` | Bound of one export; 10s when unset |

The `OTEL_RESOURCE_ATTRIBUTES` variable adds to the resource, for example the pod's name from the manifest: `k8s.pod.name=$(POD_NAME)`. The exporter also reads the standard `OTEL_EXPORTER_OTLP_*` variables the configuration leaves unset, such as `OTEL_EXPORTER_OTLP_HEADERS` for a receiver that wants an API key.

### Tempo or a collector

Spans go out in OTLP, OpenTelemetry's standard protocol, which every receiver takes alike: Tempo, Jaeger, an OpenTelemetry Collector (Grafana Alloy is one), or a vendor's agent. Sending straight to Tempo or through a collector is therefore only a matter of `endpoint`; the service does not know which it reaches. A collector is worth it to send to several backends or one that does not take OTLP, to drop or mask attributes, to sample whole traces once they end (tail sampling), or to queue while the backend is down.

## What is traced where

| Where | Span | Name | Kind |
|---|---|---|---|
| `httpserver` | Each request, continuing the caller's `traceparent` header; not the probes or `/metrics` | The route: `GET /api/game/v1/games/:code` | server |
| `grpcserver` | Each call, continuing the caller's trace; not the health service | `platform.v1.WalletService/Debit` | server |
| `grpcx.Dial` with `GRPCDialOption` | Each call; sends the trace in the metadata | the same | client |
| `httpx.Client` with `WithTracing` | Each call; sends the `traceparent` header | `POST /api/platform/v1/...` | client |
| `realtime` | Each message of a type named with `Router.Trace` | `realtime SpinRequest` | server |
| `db` (MySQL), `db/postgres` | Each statement, transaction begin, commit and rollback, in gorm's `WithContext` context | `sql.stmt.exec`, `sql.stmt.query` (gorm prepares its statements), `sql.conn.begin_tx`, `sql.tx.commit`, … | client |
| `db` (Redis) | Each command and pipeline | `get`, `set`, `pipeline …` | client |
| `outbox.JetStreamHandler` | Each publish of a message written in a trace | `send <topic>` | producer |
| `StartConsume` | The handling of a message, a child of its publish | `process <subject>` | consumer |

Nothing a span records is a value:
- MySQL and PostgreSQL spans keep the SQL with `?` or `$1`, never the arguments.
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

## Messages

`Messaging` starts the spans of messages whatever the broker. A `tracing.Message` describes one: its system (`nats`, `kafka`), destination (subject, topic), header as a carrier, and, consuming, its consumer group. The broker's package builds it, so a span's name, kind and attributes (`messaging.system.name`, `messaging.destination.name`, `messaging.operation.type`, `messaging.consumer.group.name`) are the same for every broker, and TraceQL finds them alike.

```go
// publish: StartPublish writes the trace into the header
nm := nats.NewMsg(subject)
ctx, span := tr.StartPublish(ctx, mq.PublishMessage(subject, nm.Header))
_, err := js.PublishMsg(ctx, nm)
tracing.End(span, err) // records err and marks the span failed

// consume: StartConsume continues the trace the header carries
func (c *Consumer) handle(msg jetstream.Msg) {
	ctx, span := c.tracing.StartConsume(c.ctx, mq.ConsumeMessage(msg))
	defer span.End()
	...
}
```

Another broker (Kafka, say) needs only its two adapters, a `propagation.TextMapCarrier` over its header and the functions that build the `tracing.Message`; `mq.HeaderCarrier` is NATS's. `Inject` and `Extract` carry a trace in any other carrier.

### Across the outbox

The outbox writes a message in the business transaction, and a worker publishes it later, outside the request. The trace goes along with the row:
- `outbox.Store.Add` stores the trace context of the transaction's context (`db.WithContext(ctx).Transaction(...)`) in the row's `headers` column. The column comes with schema version 2, `outbox.AddHeaders`; a table without it works as before, without traces.
- `outbox.JetStreamHandler` extracts it (`Message.TraceCarrier`), publishes the message in a producer span of that trace, and puts its context in the NATS header (`traceparent`).
- The consumer's `StartConsume` continues it.

## In tests

`tracingtest.New(t)` is a `*tracingtest.Recorder` of the test's own: an active `*tracing.Tracing` that records, in memory, the spans the production sampler keeps. Give it to the component under test; `Ended()` and `Named(name)` return the ended spans. Tests share nothing, and the untraced path is tested by giving `tracing.Disabled()` (or nil).

```go
func TestClientCarriesTheTrace(t *testing.T) {
	rec := tracingtest.New(t)
	c := httpx.NewClient(srv.URL, time.Second, httpx.WithTracing(rec))
	ctx, req := rec.Tracer("test").Start(context.Background(), "request")
	...
	spans := rec.Named("POST /internal/v1/debit")
}
```

## API

| Name | Use |
|---|---|
| `ProvideSet` | wire: `ProvideConfig`, `New`, every interface bound to `*Tracing`, `ProvideObjects` |
| `DisabledSet` | wire: every interface bound to `Disabled()`, for a program that never traces |
| `Config`, `ProvideConfig` | The configuration at `components.tracing` |
| `New(cfg, logger)` | The `*Tracing` of cfg, a lifecycle component |
| `Tracing.Active`, `Tracing.Close` | Whether it records and sends; sends the last spans |
| `Disabled()`, `FromProvider(tp)` | An inactive `*Tracing`; an active one on a provider of one's own (tests) |
| `Tracers`, `Propagator`, `Messaging`, `SQLBinder`, `RedisBinder`, `HTTPServerBinder`, `HTTPClientBinder`, `GRPCServerBinder`, `GRPCClientBinder`, `Provider` | The interfaces ([above](#the-interfaces)) |
| `Message`, `End(span, err)` | A message for its span; ending a span with its error |
| `Sampler(ratio)` | The sampler `New` uses |
| `LogFields(ctx)`, `TraceID(ctx)` | The `trace_id` and `span_id` of ctx's recorded span |
| `TraceIDKey`, `SpanIDKey` | `trace_id`, `span_id` |
| `tracingtest.New`, `Recorder.Ended`, `Recorder.Named` | Spans in tests |

## Not covered

- Metrics and logs over OTLP: metrics stay Prometheus's (package `metrics`), logs go to stdout.
- The handshake of a realtime session, sends to sessions, and the broker's messages between nodes.
- MongoDB.
