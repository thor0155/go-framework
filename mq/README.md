# mq: NATS and JetStream in the lifecycle

[繁體中文](README.zh-TW.md)

`mq` makes a [NATS](https://nats.io) connection a lifecycle component:

- configured from YAML;
- connected in phase 1, before the components that publish or subscribe;
- drained at shutdown, so messages in flight are not lost.

It also gives the connection's JetStream context, which [outbox](../outbox/README.md) publishes through.

## Setup

```go
wire.Build(
	mq.ProvideSet, // config, the connection, mq.Objects
	...
)

func provideObjects(s *httpserver.HttpServer, dbs db.Objects, mqs mq.Objects) obj.Objects {
	objs := append(obj.Objects{s}, dbs...)
	return append(objs, mqs...)
}
```

A component that publishes keeps the `mq.NatsMQ` and asks for the connection when it needs it, since the connection exists only after `Init`:

```go
func (p *Publisher) Publish(ctx context.Context, subject string, data []byte) error {
	_, err := p.nats.JetStream().Publish(ctx, subject, data)
	return err
}
```

## Configuration

```yaml
components:
  mq:
    nats:
      active: ${MQ_NATS_ACTIVE:true}
      urls: ${MQ_NATS_URLS:nats://nats:4222}   # comma separated
      name: ${POD_NAME:my-service}             # shows in the server's connection list
      username: ${MQ_NATS_USERNAME:}
      password: ${MQ_NATS_PASSWORD:}
      token: ${MQ_NATS_TOKEN:}
      inboxPrefix: ${MQ_NATS_INBOX_PREFIX:}   # e.g. _INBOX_game
      maxReconnects: ${MQ_NATS_MAX_RECONNECTS:-1}   # -1 forever, 0 never
      reconnectWait: 2s
      connectTimeout: 2s
      drainTimeout: 5s
```

| Key | Default | Meaning |
|---|---|---|
| `active` | off | Without it the component is not registered and never connects |
| `urls` | — | The servers of the cluster |
| `name` | none | The client's name, as `nats server report connections` shows it |
| `username` + `password`, or `token` | none | Credentials, when the server asks for them |
| `inboxPrefix` | `_INBOX` | The prefix of the subjects replies come back on: requests, JetStream API calls and pull consumer fetches. Give each NATS user its own, such as `_INBOX_game`, and allow that user to subscribe only to `_INBOX_game.>`: no other user can then read its replies. A prefix outside `_INBOX.` keeps it away from a user that still needs `_INBOX.>`. How replies travel, and why: [inbox.md](inbox.md) |
| `maxReconnects` | `0`: never reconnect | Set `-1` to reconnect forever, as a service should. `0` is kept as written, since it is a real choice |
| `reconnectWait` | 2 s | The wait between reconnect attempts |
| `connectTimeout` | 2 s | The time to connect at startup; a server that cannot be reached fails `Init` |
| `drainTimeout` | 5 s | At shutdown, the time to finish what subscriptions have in hand and to flush what was published |

Disconnects and reconnects are logged as warnings. Asynchronous errors, such as a slow consumer, are logged with their subject.

## Streams are infrastructure

The services publish and subscribe only. They never create or change a JetStream stream. Streams are defined outside the code: a `nats stream add --config` file applied by an init job in Compose, or a NACK `Stream` resource on Kubernetes. Replicas of two versions then cannot rewrite a stream during a rolling update, and the services' NATS account needs no stream admin rights.

## Traces across messages

A message carries the trace of whoever published it in its header (W3C `traceparent`), so the consumer's span joins that trace. tracing's `Messaging` starts the spans for every broker ([tracing](../tracing/README.md#messages)); this package gives it NATS's adapters: `HeaderCarrier`, a NATS header as a carrier, and `PublishMessage` and `ConsumeMessage`, which describe a message.

```go
// c.tracing is a tracing.Messaging, from wire
func (c *Consumer) handle(msg jetstream.Msg) {
	ctx, span := c.tracing.StartConsume(c.ctx, mq.ConsumeMessage(msg)) // "process <subject>", a child of the publish
	defer span.End()
	...
}

nm := nats.NewMsg(subject)
ctx, span := c.tracing.StartPublish(ctx, mq.PublishMessage(subject, nm.Header)) // writes the trace into the header
_, err := js.PublishMsg(ctx, nm)
tracing.End(span, err)
```

`outbox.JetStreamHandler` publishes this way.

## API

| Name | Use |
|---|---|
| `ProvideSet`, `Objects` | Wire set, and the component for the lifecycle |
| `HeaderCarrier`, `PublishMessage`, `ConsumeMessage` | The trace across a message, above |
| `NatsMQ` | `Conn()` the `*nats.Conn`; `JetStream()` its JetStream context (both nil before `Init` or when inactive) |
| `NatsConfig`, `NewNatsConfig` | The configuration above |
| `Phase` | The component's lifecycle phase (1) |
